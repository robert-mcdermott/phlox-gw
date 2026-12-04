package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

// Providers that have no OpenAI-compatible embeddings call are reached in
// their own format. The gateway turns the OpenAI request into one or more
// provider calls and builds the OpenAI response from the results.

const (
	// maxTranslatedEmbeddingInputs is the number of inputs the OpenAI API
	// accepts in one request.
	maxTranslatedEmbeddingInputs = 2048
	// embeddingsConcurrency bounds the provider calls made at once for one
	// gateway request, when a model takes fewer inputs per call than the
	// client sent.
	embeddingsConcurrency = 8
)

// embeddingsInput is an OpenAI embeddings request reduced to what the
// translated providers use.
type embeddingsInput struct {
	Texts      []string
	Dimensions int
	Base64     bool
	// Raw is the whole request, for the optional provider-specific fields.
	Raw map[string]any
}

// embeddingsFailure is an error with the HTTP status the client should get.
type embeddingsFailure struct {
	Status  int
	Message string
}

func (e *embeddingsFailure) Error() string { return e.Message }

func embeddingsBadRequest(message string) error {
	return &embeddingsFailure{Status: http.StatusBadRequest, Message: message}
}

// parseEmbeddingsInput validates the parts of an OpenAI embeddings request
// that a translated provider needs.
func parseEmbeddingsInput(raw map[string]any) (embeddingsInput, error) {
	in := embeddingsInput{Raw: raw}
	switch v := raw["input"].(type) {
	case string:
		in.Texts = []string{v}
	case []any:
		for _, item := range v {
			text, ok := item.(string)
			if !ok {
				return in, embeddingsBadRequest("this model takes text input only: input must be a string or a list of strings, not token IDs")
			}
			in.Texts = append(in.Texts, text)
		}
	default:
		return in, embeddingsBadRequest("input must be a string or a list of strings")
	}
	if len(in.Texts) == 0 {
		return in, embeddingsBadRequest("input must not be empty")
	}
	if len(in.Texts) > maxTranslatedEmbeddingInputs {
		return in, embeddingsBadRequest("input has too many items: the limit is 2048 per request")
	}
	for _, text := range in.Texts {
		if text == "" {
			return in, embeddingsBadRequest("input must not contain an empty string")
		}
	}
	if value, present := raw["dimensions"]; present && value != nil {
		number, ok := value.(float64)
		if !ok || number < 1 || number != math.Trunc(number) || number > 1<<20 {
			return in, embeddingsBadRequest("dimensions must be a positive integer")
		}
		in.Dimensions = int(number)
	}
	if value, present := raw["encoding_format"]; present && value != nil {
		switch value {
		case "float":
		case "base64":
			in.Base64 = true
		default:
			return in, embeddingsBadRequest("encoding_format must be float or base64")
		}
	}
	return in, nil
}

// stringOption reads an optional string field of the request. It reports a
// problem when the field is present but is not a string.
func (in embeddingsInput) stringOption(key string) (string, error) {
	value, present := in.Raw[key]
	if !present || value == nil {
		return "", nil
	}
	text, ok := value.(string)
	if !ok {
		return "", embeddingsBadRequest(key + " must be a string")
	}
	return strings.TrimSpace(text), nil
}

// embeddingsBatch is the result of one provider call: a vector for each text
// sent, in order, and the input tokens the provider counted. Tokens is zero
// when the provider did not report a count.
type embeddingsBatch struct {
	Vectors [][]float32
	Tokens  int
}

// embeddingSpan is one provider call's share of the inputs: texts[start:end].
type embeddingSpan struct{ start, end int }

// embeddingSpans splits count inputs into spans of at most size.
func embeddingSpans(count, size int) []embeddingSpan {
	if size < 1 {
		size = 1
	}
	var spans []embeddingSpan
	for start := 0; start < count; start += size {
		spans = append(spans, embeddingSpan{start, min(start+size, count)})
	}
	return spans
}

// runEmbeddingBatches calls embed for each span of texts with bounded
// concurrency and returns the vectors in input order. The first failure
// cancels the calls still running.
func runEmbeddingBatches(parent context.Context, texts []string, spans []embeddingSpan, embed func(context.Context, []string) (embeddingsBatch, error)) (embeddingsBatch, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var (
		mu       sync.Mutex
		firstErr error
		total    embeddingsBatch
		wg       sync.WaitGroup
	)
	total.Vectors = make([][]float32, len(texts))
	slots := make(chan struct{}, embeddingsConcurrency)
	for _, sp := range spans {
		if ctx.Err() != nil {
			break
		}
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			if ctx.Err() != nil {
				return
			}
			batch, err := embed(ctx, texts[sp.start:sp.end])
			if err == nil && len(batch.Vectors) != sp.end-sp.start {
				err = &embeddingsFailure{Status: http.StatusBadGateway, Message: "the provider returned a different number of embeddings than inputs"}
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
					cancel()
				}
				return
			}
			copy(total.Vectors[sp.start:sp.end], batch.Vectors)
			total.Tokens += batch.Tokens
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return embeddingsBatch{}, firstErr
	}
	if err := parent.Err(); err != nil {
		return embeddingsBatch{}, err
	}
	return total, nil
}

// openAIEmbeddingsBody builds the OpenAI embeddings response.
func openAIEmbeddingsBody(model string, vectors [][]float32, asBase64 bool, tokens int) ([]byte, error) {
	data := make([]map[string]any, len(vectors))
	for i, vector := range vectors {
		var embedding any = vector
		if asBase64 {
			embedding = base64Embedding(vector)
		} else if vector == nil {
			embedding = []float32{}
		}
		data[i] = map[string]any{"object": "embedding", "index": i, "embedding": embedding}
	}
	return json.Marshal(map[string]any{
		"object": "list",
		"data":   data,
		"model":  model,
		"usage":  map[string]any{"prompt_tokens": tokens, "total_tokens": tokens},
	})
}

// base64Embedding encodes a vector the way OpenAI does for
// encoding_format base64: little-endian 32-bit floats.
func base64Embedding(vector []float32) string {
	raw := make([]byte, 4*len(vector))
	for i, value := range vector {
		binary.LittleEndian.PutUint32(raw[4*i:], math.Float32bits(value))
	}
	return base64.StdEncoding.EncodeToString(raw)
}

// callTranslatedEmbeddings runs an embeddings request against a provider that
// is reached in its own format and returns an OpenAI-shaped result.
func (s *Server) callTranslatedEmbeddings(parent context.Context, route store.RoutedModel, raw map[string]any, timeout time.Duration) upstreamResult {
	protocol := providerProtocol(route.Provider)
	fail := func(status int, message string, latency int64) upstreamResult {
		return upstreamResult{Route: route, Protocol: protocol, Status: status, ErrorText: message, LatencyMS: latency}
	}
	in, err := parseEmbeddingsInput(raw)
	if err != nil {
		return fail(http.StatusBadRequest, err.Error(), 0)
	}
	ctx, cancel := contextWithOptionalTimeout(parent, timeout)
	defer cancel()
	traceCtx, finishTrace := s.upstreamTrace(ctx, route, protocol, "embeddings")
	start := time.Now()
	var batch embeddingsBatch
	if route.Provider.Type == "bedrock" {
		batch, err = s.bedrockEmbeddings(traceCtx, route, in)
	} else {
		batch, err = s.vertexEmbeddings(traceCtx, route, in)
	}
	latencyDuration := time.Since(start)
	latency := latencyDuration.Milliseconds()
	if err != nil {
		status := http.StatusBadGateway
		var failure *embeddingsFailure
		if errors.As(err, &failure) {
			status = failure.Status
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
		}
		finishTrace(status, err.Error(), latencyDuration)
		return fail(status, err.Error(), latency)
	}
	if batch.Tokens == 0 {
		batch.Tokens = estimateEmbeddingsInputTokens(raw["input"])
	}
	body, err := openAIEmbeddingsBody(route.Model.Route, batch.Vectors, in.Base64, batch.Tokens)
	if err != nil {
		finishTrace(http.StatusInternalServerError, err.Error(), latencyDuration)
		return fail(http.StatusInternalServerError, err.Error(), latency)
	}
	finishTrace(http.StatusOK, "", latencyDuration)
	return upstreamResult{
		Route:     route,
		Protocol:  protocol,
		Status:    http.StatusOK,
		Headers:   http.Header{"Content-Type": []string{"application/json"}},
		Body:      body,
		LatencyMS: latency,
	}
}
