package agent

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/responses"
	"github.com/openai/openai-go/v3/shared"
)

// builtResponsesRequest keeps a capture-only rendering beside the SDK params so
// image bytes never need to be marshaled into the raw-capture document.
type builtResponsesRequest struct {
	params       responses.ResponseNewParams
	captureInput []any
	hasImages    bool
}

func buildResponsesRequest(req LLMRequest) (builtResponsesRequest, error) {
	messages := responsesRequestMessages(req)
	built := builtResponsesRequest{
		params:       responses.ResponseNewParams{Model: shared.ResponsesModel(req.Model)},
		captureInput: make([]any, 0, len(messages)),
	}
	input := make([]responses.ResponseInputItemUnionParam, 0, len(messages))
	instructionsFound := false
	appendItem := func(item responses.ResponseInputItemUnionParam, capture any) {
		input = append(input, item)
		if capture == nil {
			capture = item
		}
		built.captureInput = append(built.captureInput, capture)
	}

	for i, message := range messages {
		if message.Role != "user" && len(message.Images) > 0 {
			return builtResponsesRequest{}, fmt.Errorf("responses client: message %d role %q cannot carry images", i, message.Role)
		}
		switch message.Role {
		case "system", "developer":
			if !instructionsFound {
				built.params.Instructions = openai.String(message.Content)
				instructionsFound = true
				continue
			}
			item := responses.ResponseInputItemParamOfInputMessage(
				responses.ResponseInputMessageContentListParam{responses.ResponseInputContentParamOfInputText(message.Content)},
				message.Role,
			)
			item.OfInputMessage.Type = "message"
			appendItem(item, nil)
		case "user":
			content := make(responses.ResponseInputMessageContentListParam, 0, len(message.Images)+1)
			content = append(content, responses.ResponseInputContentParamOfInputText(message.Content))
			for _, image := range message.Images {
				content = append(content, responses.ResponseInputContentUnionParam{
					OfInputImage: &responses.ResponseInputImageParam{
						ImageURL: openai.String(responsesImageDataURL(image)),
					},
				})
			}
			item := responses.ResponseInputItemParamOfInputMessage(content, message.Role)
			item.OfInputMessage.Type = "message"
			if len(message.Images) == 0 {
				appendItem(item, nil)
				continue
			}
			built.hasImages = true
			captureContent := make([]any, 0, len(content))
			captureContent = append(captureContent, responses.ResponseInputContentParamOfInputText(message.Content))
			for _, image := range message.Images {
				captureContent = append(captureContent, redactedImagePart(image.MIMEType, image.Data, image.AttachmentID))
			}
			appendItem(item, captureResponsesInputMessage{
				Type: "message", Role: message.Role, Content: captureContent,
			})
		case "assistant":
			if message.Content != "" || len(message.ToolCalls) == 0 {
				item := responses.ResponseInputItemUnionParam{OfOutputMessage: &responses.ResponseOutputMessageParam{
					Status: "completed",
					Content: []responses.ResponseOutputMessageContentUnionParam{{
						OfOutputText: &responses.ResponseOutputTextParam{Text: message.Content},
					}},
				}}
				appendItem(item, nil)
			}
			for _, call := range message.ToolCalls {
				if call.ID == "" || call.Function.Name == "" {
					return builtResponsesRequest{}, fmt.Errorf("responses client: assistant tool call requires call_id and name")
				}
				item := responses.ResponseInputItemParamOfFunctionCall(call.Function.Arguments, call.ID, call.Function.Name)
				item.OfFunctionCall.Status = "completed"
				appendItem(item, nil)
			}
		case "tool":
			if message.ToolCallID == "" {
				return builtResponsesRequest{}, fmt.Errorf("responses client: tool message %d requires tool_call_id", i)
			}
			appendItem(responses.ResponseInputItemParamOfFunctionCallOutput(message.ToolCallID, message.Content), nil)
		default:
			return builtResponsesRequest{}, fmt.Errorf("responses client: unsupported message role %q at index %d", message.Role, i)
		}
	}
	built.params.Input = responses.ResponseNewParamsInputUnion{OfInputItemList: responses.ResponseInputParam(input)}
	if req.MaxCompletionTokens > 0 {
		built.params.MaxOutputTokens = openai.Int(int64(req.MaxCompletionTokens))
	}
	if req.Thinking {
		built.params.Reasoning = shared.ReasoningParam{Effort: shared.ReasoningEffort(req.ReasoningEffort)}
	}
	if len(req.Tools) > 0 {
		tools, err := parseResponsesTools(req.Tools)
		if err != nil {
			return builtResponsesRequest{}, fmt.Errorf("responses client: parse tools: %w", err)
		}
		built.params.Tools = tools
	}
	if len(req.ResponseFormat) > 0 {
		format, err := parseResponsesResponseFormat(req.ResponseFormat)
		if err != nil {
			return builtResponsesRequest{}, fmt.Errorf("responses client: parse response_format: %w", err)
		}
		built.params.Text.Format = format
	}
	return built, nil
}

// responsesRequestMessages attaches the vision side channel to the last user
// message, matching the Chat Completions client's text-then-image ordering.
func responsesRequestMessages(req LLMRequest) []Message {
	if req.vision == nil {
		return req.Messages
	}
	messages := slices.Clone(req.Messages)
	image := MessageImage{MIMEType: req.vision.MIMEType, Data: req.vision.Data}
	for i, message := range slices.Backward(messages) {
		if message.Role != "user" {
			continue
		}
		messages[i].Images = append(slices.Clone(message.Images), image)
		return messages
	}
	return append(messages, Message{Role: "user", Images: []MessageImage{image}})
}

func responsesImageDataURL(image MessageImage) string {
	return "data:" + image.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(image.Data)
}

func parseResponsesTools(raw []byte) ([]responses.ToolUnionParam, error) {
	var wire []struct {
		Type     string          `json:"type"`
		Function json.RawMessage `json:"function"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, err
	}
	tools := make([]responses.ToolUnionParam, 0, len(wire))
	for i, item := range wire {
		if item.Type != "function" {
			return nil, fmt.Errorf("tool %d: unsupported type %q (want function)", i, item.Type)
		}
		var definition shared.FunctionDefinitionParam
		if err := json.Unmarshal(item.Function, &definition); err != nil {
			return nil, fmt.Errorf("tool %d: unmarshal function definition: %w", i, err)
		}
		if definition.Name == "" {
			return nil, fmt.Errorf("tool %d: function name is required", i)
		}
		strict := definition.Strict
		if !strict.Valid() {
			strict = openai.Bool(false)
		}
		tools = append(tools, responses.ToolUnionParam{OfFunction: &responses.FunctionToolParam{
			Name:        definition.Name,
			Description: definition.Description,
			Strict:      strict,
			Parameters:  map[string]any(definition.Parameters),
		}})
	}
	return tools, nil
}

func parseResponsesResponseFormat(raw json.RawMessage) (responses.ResponseFormatTextConfigUnionParam, error) {
	chatFormat, err := parseResponseFormat(raw)
	if err != nil {
		return responses.ResponseFormatTextConfigUnionParam{}, err
	}
	if chatFormat.OfJSONSchema == nil {
		return responses.ResponseFormatTextConfigUnionParam{}, fmt.Errorf("response_format: only json_schema is supported")
	}
	inner := chatFormat.OfJSONSchema.JSONSchema
	schema, ok := inner.Schema.(map[string]any)
	if !ok {
		return responses.ResponseFormatTextConfigUnionParam{}, fmt.Errorf("response_format: json_schema.schema must be an object")
	}
	return responses.ResponseFormatTextConfigUnionParam{OfJSONSchema: &responses.ResponseFormatTextJSONSchemaConfigParam{
		Name: inner.Name, Description: inner.Description, Strict: inner.Strict, Schema: schema,
	}}, nil
}

type captureResponsesInputMessage struct {
	Type    string `json:"type"`
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

func captureResponsesRequestJSON(built builtResponsesRequest) ([]byte, error) {
	if !built.hasImages {
		return json.Marshal(built.params)
	}
	sansInput := built.params
	sansInput.Input = responses.ResponseNewParamsInputUnion{}
	base, err := json.Marshal(sansInput)
	if err != nil {
		return nil, fmt.Errorf("raw capture: marshal input-less responses params: %w", err)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(base, &document); err != nil {
		return nil, fmt.Errorf("raw capture: decode input-less responses params: %w", err)
	}
	input, err := json.Marshal(built.captureInput)
	if err != nil {
		return nil, fmt.Errorf("raw capture: marshal redacted responses input: %w", err)
	}
	document["input"] = input
	return json.Marshal(document)
}
