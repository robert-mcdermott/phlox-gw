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
	"sync/atomic"
	"testing"
)

func TestParseEmbeddingsInput(t *testing.T) {
	in, err := parseEmbeddingsInput(map[string]any{"input": "one", "dimensions": float64(256), "encoding_format": "base64"})
	if err != nil || len(in.Texts) != 1 || in.Texts[0] != "one" || in.Dimensions != 256 || !in.Base64 {
		t.Fatalf("single input: %#v err = %v", in, err)
	}
	in, err = parseEmbeddingsInput(map[string]any{"input": []any{"one", "two"}, "encoding_format": "float", "dimensions": nil})
	if err != nil || len(in.Texts) != 2 || in.Dimensions != 0 || in.Base64 {
		t.Fatalf("list input: %#v err = %v", in, err)
	}

	tooMany := make([]any, maxTranslatedEmbeddingInputs+1)
	for i := range tooMany {
		tooMany[i] = "text"
	}
	for name, tc := range map[string]struct {
		raw  map[string]any
		want string
	}{
		"token ids":       {map[string]any{"input": []any{float64(1), float64(2)}}, "text input only"},
		"token id lists":  {map[string]any{"input": []any{[]any{float64(1)}}}, "text input only"},
		"number":          {map[string]any{"input": float64(3)}, "string or a list of strings"},
		"empty list":      {map[string]any{"input": []any{}}, "must not be empty"},
		"empty string":    {map[string]any{"input": []any{"a", ""}}, "empty string"},
		"too many":        {map[string]any{"input": tooMany}, "too many items"},
		"zero dimensions": {map[string]any{"input": "a", "dimensions": float64(0)}, "dimensions"},
		"fractional":      {map[string]any{"input": "a", "dimensions": 12.5}, "dimensions"},
		"text dimensions": {map[string]any{"input": "a", "dimensions": "256"}, "dimensions"},
		"bad format":      {map[string]any{"input": "a", "encoding_format": "hex"}, "encoding_format"},
	} {
		_, err := parseEmbeddingsInput(tc.raw)
		var failure *embeddingsFailure
		if !errors.As(err, &failure) || failure.Status != http.StatusBadRequest || !strings.Contains(failure.Message, tc.want) {
			t.Errorf("%s: err = %v, want a 400 mentioning %q", name, err, tc.want)
		}
	}
}

func TestOpenAIEmbeddingsBodyFloatAndBase64(t *testing.T) {
	vectors := [][]float32{{0.5, -1.25}, {3, 0}}
	body, err := openAIEmbeddingsBody("team/embed", vectors, false, 7)
	if err != nil {
		t.Fatalf("float body: %v", err)
	}
	var floats struct {
		Object string `json:"object"`
		Model  string `json:"model"`
		Data   []struct {
			Object    string    `json:"object"`
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
		Usage struct {
			PromptTokens int `json:"prompt_tokens"`
			TotalTokens  int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &floats); err != nil {
		t.Fatalf("decode: %v body = %s", err, body)
	}
	if floats.Object != "list" || floats.Model != "team/embed" || len(floats.Data) != 2 || floats.Usage.PromptTokens != 7 || floats.Usage.TotalTokens != 7 {
		t.Fatalf("unexpected body: %s", body)
	}
	if floats.Data[1].Object != "embedding" || floats.Data[1].Index != 1 || floats.Data[0].Embedding[1] != -1.25 || floats.Data[1].Embedding[0] != 3 {
		t.Fatalf("unexpected data: %s", body)
	}

	body, err = openAIEmbeddingsBody("team/embed", vectors, true, 7)
	if err != nil {
		t.Fatalf("base64 body: %v", err)
	}
	var encoded struct {
		Data []struct {
			Embedding string `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &encoded); err != nil {
		t.Fatalf("decode: %v body = %s", err, body)
	}
	rawBytes, err := base64.StdEncoding.DecodeString(encoded.Data[0].Embedding)
	if err != nil || len(rawBytes) != 8 {
		t.Fatalf("base64 embedding = %q err = %v", encoded.Data[0].Embedding, err)
	}
	// OpenAI clients read the bytes as little-endian 32-bit floats.
	first := math.Float32frombits(binary.LittleEndian.Uint32(rawBytes[0:4]))
	second := math.Float32frombits(binary.LittleEndian.Uint32(rawBytes[4:8]))
	if first != 0.5 || second != -1.25 {
		t.Fatalf("decoded = %v, %v", first, second)
	}
}

func TestRunEmbeddingBatchesKeepsOrderAndSumsTokens(t *testing.T) {
	texts := make([]string, 25)
	for i := range texts {
		texts[i] = string(rune('a' + i))
	}
	var mu sync.Mutex
	var sizes []int
	var running, peak atomic.Int32
	result, err := runEmbeddingBatches(context.Background(), texts, embeddingSpans(len(texts), 4), func(_ context.Context, batch []string) (embeddingsBatch, error) {
		now := running.Add(1)
		for {
			old := peak.Load()
			if now <= old || peak.CompareAndSwap(old, now) {
				break
			}
		}
		defer running.Add(-1)
		mu.Lock()
		sizes = append(sizes, len(batch))
		mu.Unlock()
		out := embeddingsBatch{Tokens: len(batch)}
		for _, text := range batch {
			out.Vectors = append(out.Vectors, []float32{float32(text[0])})
		}
		return out, nil
	})
	if err != nil {
		t.Fatalf("runEmbeddingBatches: %v", err)
	}
	if len(sizes) != 7 || result.Tokens != 25 || len(result.Vectors) != 25 {
		t.Fatalf("calls = %d tokens = %d vectors = %d", len(sizes), result.Tokens, len(result.Vectors))
	}
	for i, vector := range result.Vectors {
		if len(vector) != 1 || vector[0] != float32('a'+i) {
			t.Fatalf("vector %d = %v: results are out of order", i, vector)
		}
	}
	if peak.Load() > embeddingsConcurrency {
		t.Fatalf("peak concurrency = %d, limit is %d", peak.Load(), embeddingsConcurrency)
	}
}

func TestRunEmbeddingBatchesStopsOnFailure(t *testing.T) {
	texts := make([]string, 200)
	for i := range texts {
		texts[i] = "text"
	}
	var calls atomic.Int32
	_, err := runEmbeddingBatches(context.Background(), texts, embeddingSpans(len(texts), 1), func(ctx context.Context, _ []string) (embeddingsBatch, error) {
		if calls.Add(1) == 3 {
			return embeddingsBatch{}, &embeddingsFailure{Status: http.StatusTooManyRequests, Message: "throttled"}
		}
		return embeddingsBatch{Vectors: [][]float32{{1}}}, nil
	})
	var failure *embeddingsFailure
	if !errors.As(err, &failure) || failure.Status != http.StatusTooManyRequests {
		t.Fatalf("err = %v, want the provider's 429", err)
	}
	if calls.Load() == 200 {
		t.Fatal("every input was sent after a call had failed")
	}

	_, err = runEmbeddingBatches(context.Background(), []string{"a", "b"}, embeddingSpans(2, 2), func(context.Context, []string) (embeddingsBatch, error) {
		return embeddingsBatch{Vectors: [][]float32{{1}}}, nil
	})
	if !errors.As(err, &failure) || failure.Status != http.StatusBadGateway {
		t.Fatalf("err = %v, want a 502 for a short result", err)
	}
}
