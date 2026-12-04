package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	urlpkg "net/url"
	"strings"

	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

// Vertex AI embedding models are called with their own methods. The text
// embedding models and gemini-embedding-001 use predict; later Gemini
// embedding models use embedContent, which takes one input.

const (
	// Limits of one predict request for the text embedding models.
	vertexEmbedMaxInstances = 250
	// vertexEmbedTokenBudget is the estimated tokens put in one request. It
	// is below the limit because the estimate is rough.
	vertexEmbedTokenBudget = 14000

	vertexEmbedResponseLimit = 64 << 20
)

// vertexEmbeddingModel splits a model ID into publisher and model. A bare
// name gets the google publisher.
func vertexEmbeddingModel(modelID string) (publisher, model string) {
	if before, after, found := strings.Cut(modelID, "/"); found {
		return before, after
	}
	return "google", modelID
}

// vertexEmbeddingUsesEmbedContent reports whether the model is called with
// embedContent instead of predict.
func vertexEmbeddingUsesEmbedContent(model string) bool {
	return strings.HasPrefix(model, "gemini-embedding-") && !strings.HasPrefix(model, "gemini-embedding-001")
}

func vertexEmbeddingEndpoint(p store.Provider, modelID, method string) string {
	publisher, model := vertexEmbeddingModel(modelID)
	return vertexLocationRoot(p) + "/publishers/" + urlpkg.PathEscape(publisher) + "/models/" + urlpkg.PathEscape(model) + ":" + method
}

// vertexPredictSpans groups the inputs into predict requests that stay within
// the limits on instances and total tokens.
func vertexPredictSpans(model string, texts []string) []embeddingSpan {
	if strings.HasPrefix(model, "gemini-embedding-") {
		// One input per request.
		return embeddingSpans(len(texts), 1)
	}
	var spans []embeddingSpan
	start, tokens := 0, 0
	for i, text := range texts {
		cost := estimateTextTokens(text)
		if i > start && (i-start >= vertexEmbedMaxInstances || tokens+cost > vertexEmbedTokenBudget) {
			spans = append(spans, embeddingSpan{start, i})
			start, tokens = i, 0
		}
		tokens += cost
	}
	return append(spans, embeddingSpan{start, len(texts)})
}

// vertexEmbeddings embeds the request's texts with a Vertex AI model.
func (s *Server) vertexEmbeddings(ctx context.Context, route store.RoutedModel, in embeddingsInput) (embeddingsBatch, error) {
	taskType, err := in.stringOption("task_type")
	if err != nil {
		return embeddingsBatch{}, err
	}
	_, model := vertexEmbeddingModel(route.Model.ModelID)
	if vertexEmbeddingUsesEmbedContent(model) {
		if taskType != "" {
			return embeddingsBatch{}, embeddingsBadRequest("this model does not take task_type: describe the task in the input text")
		}
		endpoint := vertexEmbeddingEndpoint(route.Provider, route.Model.ModelID, "embedContent")
		return runEmbeddingBatches(ctx, in.Texts, embeddingSpans(len(in.Texts), 1), func(ctx context.Context, texts []string) (embeddingsBatch, error) {
			request := map[string]any{"content": map[string]any{"parts": []map[string]any{{"text": texts[0]}}}}
			if in.Dimensions > 0 {
				request["embedContentConfig"] = map[string]any{"outputDimensionality": in.Dimensions}
			}
			var response struct {
				Embedding struct {
					Values []float32 `json:"values"`
				} `json:"embedding"`
				UsageMetadata struct {
					PromptTokenCount int `json:"promptTokenCount"`
				} `json:"usageMetadata"`
			}
			if err := s.postVertexEmbeddings(ctx, route.Provider, endpoint, request, &response); err != nil {
				return embeddingsBatch{}, err
			}
			if len(response.Embedding.Values) == 0 {
				return embeddingsBatch{}, &embeddingsFailure{Status: http.StatusBadGateway, Message: "Vertex AI returned no embedding"}
			}
			return embeddingsBatch{Vectors: [][]float32{response.Embedding.Values}, Tokens: response.UsageMetadata.PromptTokenCount}, nil
		})
	}
	endpoint := vertexEmbeddingEndpoint(route.Provider, route.Model.ModelID, "predict")
	return runEmbeddingBatches(ctx, in.Texts, vertexPredictSpans(model, in.Texts), func(ctx context.Context, texts []string) (embeddingsBatch, error) {
		instances := make([]map[string]any, len(texts))
		for i, text := range texts {
			instances[i] = map[string]any{"content": text}
			if taskType != "" {
				instances[i]["task_type"] = taskType
			}
		}
		request := map[string]any{"instances": instances}
		if in.Dimensions > 0 {
			request["parameters"] = map[string]any{"outputDimensionality": in.Dimensions}
		}
		var response struct {
			Predictions []struct {
				Embeddings struct {
					Values     []float32 `json:"values"`
					Statistics struct {
						TokenCount int `json:"token_count"`
					} `json:"statistics"`
				} `json:"embeddings"`
			} `json:"predictions"`
		}
		if err := s.postVertexEmbeddings(ctx, route.Provider, endpoint, request, &response); err != nil {
			return embeddingsBatch{}, err
		}
		var batch embeddingsBatch
		for _, prediction := range response.Predictions {
			if len(prediction.Embeddings.Values) == 0 {
				return embeddingsBatch{}, &embeddingsFailure{Status: http.StatusBadGateway, Message: "Vertex AI returned no embedding"}
			}
			batch.Vectors = append(batch.Vectors, prediction.Embeddings.Values)
			batch.Tokens += prediction.Embeddings.Statistics.TokenCount
		}
		return batch, nil
	})
}

// postVertexEmbeddings sends one embeddings call and decodes a successful
// response into dest. A provider error keeps its status and message.
func (s *Server) postVertexEmbeddings(ctx context.Context, p store.Provider, endpoint string, request any, dest any) error {
	body, err := json.Marshal(request)
	if err != nil {
		return &embeddingsFailure{Status: http.StatusInternalServerError, Message: err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return &embeddingsFailure{Status: http.StatusInternalServerError, Message: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Phlox-GW/0.1")
	resp, err := s.sendUpstream(req, p)
	if err != nil {
		return &embeddingsFailure{Status: http.StatusBadGateway, Message: err.Error()}
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, vertexEmbedResponseLimit))
	if err != nil {
		return &embeddingsFailure{Status: http.StatusBadGateway, Message: err.Error()}
	}
	if resp.StatusCode >= 400 {
		return &embeddingsFailure{Status: resp.StatusCode, Message: googleErrorMessage(responseBody)}
	}
	if err := json.Unmarshal(responseBody, dest); err != nil {
		return &embeddingsFailure{Status: http.StatusBadGateway, Message: "Vertex AI returned a response that could not be read"}
	}
	return nil
}

// googleErrorMessage returns the message of a Google API error body, or the
// body itself when it has another form.
func googleErrorMessage(body []byte) string {
	var parsed struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil && parsed.Error.Message != "" {
		if parsed.Error.Status != "" {
			return parsed.Error.Status + ": " + parsed.Error.Message
		}
		return parsed.Error.Message
	}
	text := strings.TrimSpace(string(body))
	if len(text) > 2000 {
		text = text[:2000]
	}
	return text
}
