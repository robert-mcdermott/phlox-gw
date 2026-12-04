package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

// Bedrock embedding models are called with InvokeModel, and each model family
// has its own request and response body.

const (
	bedrockEmbedTitanV1  = "titan-v1"
	bedrockEmbedTitanV2  = "titan-v2"
	bedrockEmbedCohereV3 = "cohere-v3"
	bedrockEmbedCohereV4 = "cohere-v4"

	// cohereEmbedBatchSize is the number of texts Cohere Embed takes in one
	// call. Titan models take one.
	cohereEmbedBatchSize = 96

	// bedrockInputTokenHeader carries the input token count for models whose
	// response body has none. Bedrock does not document it, so its absence is
	// expected and the count is then estimated.
	bedrockInputTokenHeader = "X-Amzn-Bedrock-Input-Token-Count"
)

// bedrockEmbeddingFamily names the request format for a Bedrock model ID,
// which may carry an inference profile prefix or be part of an ARN. It
// returns "" for a model the gateway cannot call for embeddings.
func bedrockEmbeddingFamily(modelID string) string {
	id := strings.ToLower(modelID)
	switch {
	case strings.Contains(id, "amazon.titan-embed-text-v2"):
		return bedrockEmbedTitanV2
	case strings.Contains(id, "amazon.titan-embed-text-v1"), strings.Contains(id, "amazon.titan-embed-g1-text"):
		return bedrockEmbedTitanV1
	case strings.Contains(id, "cohere.embed-v4"):
		return bedrockEmbedCohereV4
	case strings.Contains(id, "cohere.embed-english-v3"), strings.Contains(id, "cohere.embed-multilingual-v3"):
		return bedrockEmbedCohereV3
	default:
		return ""
	}
}

// bedrockEmbeddingCall holds what differs between model families.
type bedrockEmbeddingCall struct {
	batchSize int
	request   func(texts []string) any
	vectors   func(body []byte) (embeddingsBatch, error)
}

func bedrockEmbeddingCallFor(family string, in embeddingsInput) (bedrockEmbeddingCall, error) {
	switch family {
	case bedrockEmbedTitanV1, bedrockEmbedTitanV2:
		if family == bedrockEmbedTitanV1 && in.Dimensions > 0 {
			return bedrockEmbeddingCall{}, embeddingsBadRequest("this model has one output size: remove dimensions")
		}
		return bedrockEmbeddingCall{
			batchSize: 1,
			request: func(texts []string) any {
				body := map[string]any{"inputText": texts[0]}
				if in.Dimensions > 0 {
					body["dimensions"] = in.Dimensions
				}
				return body
			},
			vectors: titanEmbeddingVectors,
		}, nil
	case bedrockEmbedCohereV3, bedrockEmbedCohereV4:
		if family == bedrockEmbedCohereV3 && in.Dimensions > 0 {
			return bedrockEmbeddingCall{}, embeddingsBadRequest("this model has one output size: remove dimensions")
		}
		inputType, err := in.stringOption("input_type")
		if err != nil {
			return bedrockEmbeddingCall{}, err
		}
		if inputType == "" {
			inputType = "search_document"
		}
		truncate, err := in.stringOption("truncate")
		if err != nil {
			return bedrockEmbeddingCall{}, err
		}
		return bedrockEmbeddingCall{
			batchSize: cohereEmbedBatchSize,
			request: func(texts []string) any {
				body := map[string]any{"texts": texts, "input_type": inputType, "embedding_types": []string{"float"}}
				if truncate != "" {
					body["truncate"] = truncate
				}
				if in.Dimensions > 0 {
					body["output_dimension"] = in.Dimensions
				}
				return body
			},
			vectors: cohereEmbeddingVectors,
		}, nil
	default:
		return bedrockEmbeddingCall{}, embeddingsBadRequest("this Bedrock model is not a supported embedding model: use Amazon Titan Text Embeddings or Cohere Embed")
	}
}

func titanEmbeddingVectors(body []byte) (embeddingsBatch, error) {
	var out struct {
		Embedding  []float32 `json:"embedding"`
		TokenCount int       `json:"inputTextTokenCount"`
	}
	if err := json.Unmarshal(body, &out); err != nil || len(out.Embedding) == 0 {
		return embeddingsBatch{}, &embeddingsFailure{Status: http.StatusBadGateway, Message: "Bedrock returned no embedding"}
	}
	return embeddingsBatch{Vectors: [][]float32{out.Embedding}, Tokens: out.TokenCount}, nil
}

// cohereEmbeddingVectors reads a Cohere Embed response. The embeddings are a
// list of vectors, or an object with a list for each requested type.
func cohereEmbeddingVectors(body []byte) (embeddingsBatch, error) {
	var out struct {
		Embeddings json.RawMessage `json:"embeddings"`
	}
	noEmbeddings := &embeddingsFailure{Status: http.StatusBadGateway, Message: "Bedrock returned no embeddings"}
	if err := json.Unmarshal(body, &out); err != nil {
		return embeddingsBatch{}, noEmbeddings
	}
	var vectors [][]float32
	if err := json.Unmarshal(out.Embeddings, &vectors); err != nil {
		var byType struct {
			Float [][]float32 `json:"float"`
		}
		if err := json.Unmarshal(out.Embeddings, &byType); err != nil {
			return embeddingsBatch{}, noEmbeddings
		}
		vectors = byType.Float
	}
	if len(vectors) == 0 {
		return embeddingsBatch{}, noEmbeddings
	}
	return embeddingsBatch{Vectors: vectors}, nil
}

// bedrockEmbeddings embeds the request's texts with a Bedrock model.
func (s *Server) bedrockEmbeddings(ctx context.Context, route store.RoutedModel, in embeddingsInput) (embeddingsBatch, error) {
	call, err := bedrockEmbeddingCallFor(bedrockEmbeddingFamily(route.Model.ModelID), in)
	if err != nil {
		return embeddingsBatch{}, err
	}
	client, err := s.bedrockClient(ctx, route.Provider)
	if err != nil {
		return embeddingsBatch{}, &embeddingsFailure{Status: http.StatusBadGateway, Message: "Bedrock configuration failed: " + err.Error()}
	}
	invoker, ok := client.(BedrockInvokeClient)
	if !ok {
		return embeddingsBatch{}, &embeddingsFailure{Status: http.StatusNotImplemented, Message: "this Bedrock client cannot call embedding models"}
	}
	return runEmbeddingBatches(ctx, in.Texts, embeddingSpans(len(in.Texts), call.batchSize), func(ctx context.Context, texts []string) (embeddingsBatch, error) {
		body, err := json.Marshal(call.request(texts))
		if err != nil {
			return embeddingsBatch{}, &embeddingsFailure{Status: http.StatusInternalServerError, Message: err.Error()}
		}
		output, err := invoker.InvokeModel(ctx, &bedrockruntime.InvokeModelInput{
			ModelId:     aws.String(route.Model.ModelID),
			Body:        body,
			ContentType: aws.String("application/json"),
			Accept:      aws.String("application/json"),
		})
		if err != nil {
			return embeddingsBatch{}, &embeddingsFailure{Status: bedrockErrorStatus(err), Message: bedrockErrorMessage(err)}
		}
		batch, err := call.vectors(output.Body)
		if err != nil {
			return embeddingsBatch{}, err
		}
		if batch.Tokens == 0 {
			batch.Tokens = bedrockInputTokenCount(output)
		}
		return batch, nil
	})
}

// bedrockInputTokenCount reads the input token count from the response
// headers. It returns 0 when the header is absent.
func bedrockInputTokenCount(output *bedrockruntime.InvokeModelOutput) int {
	response, ok := awsmiddleware.GetRawResponse(output.ResultMetadata).(*smithyhttp.Response)
	if !ok || response == nil || response.Response == nil {
		return 0
	}
	count, err := strconv.Atoi(response.Header.Get(bedrockInputTokenHeader))
	if err != nil || count < 0 {
		return 0
	}
	return count
}
