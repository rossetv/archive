package ai

import (
	"context"
	"encoding/json"
	"testing"
)

var lookSchema = json.RawMessage(`{"type":"object"}`)

func look(provider Provider, url string) (json.RawMessage, Usage, error) {
	c := New(provider, fakeKey, WithBaseURL(url))
	return c.Look(context.Background(), "m", "sys", "which?", [][]byte{[]byte("a"), []byte("b")}, lookSchema)
}

func TestLookSendsThePicturesInOrderToAnthropic(t *testing.T) {
	s, cap := serve(t, 200, anthropicText(`{"k":1}`), nil)
	got, u, err := look(Anthropic, s.URL)
	if err != nil || string(got) != `{"k":1}` || u != (Usage{17, 5, 7, 0}) {
		t.Fatalf("got %s usage %+v err %v", got, u, err)
	}
	if sys := cap.body["system"].([]any)[0].(map[string]any); sys["text"] != "sys" {
		t.Fatalf("system = %v", sys)
	}
	f := cap.body["output_config"].(map[string]any)["format"].(map[string]any)
	if f["type"] != "json_schema" || f["schema"].(map[string]any)["type"] != "object" {
		t.Fatalf("format = %v", f)
	}
	content := cap.body["messages"].([]any)[0].(map[string]any)["content"].([]any)
	if len(content) != 3 || content[0].(map[string]any)["text"] != "which?" {
		t.Fatalf("content = %v", content)
	}
	for i, data := range []string{"YQ==", "Yg=="} {
		img := content[i+1].(map[string]any)
		src := img["source"].(map[string]any)
		if img["type"] != "image" || src["type"] != "base64" || src["media_type"] != "image/jpeg" || src["data"] != data {
			t.Fatalf("picture %d = %v", i, img)
		}
	}
}

func TestLookSendsThePicturesInOrderToOpenAI(t *testing.T) {
	s, cap := serve(t, 200, openAIText(`{"k":1}`), nil)
	got, u, err := look(OpenAI, s.URL)
	if err != nil || string(got) != `{"k":1}` || u != (Usage{11, 6, 3, 0}) {
		t.Fatalf("got %s usage %+v err %v", got, u, err)
	}
	if cap.body["instructions"] != "sys" || cap.body["store"] != false {
		t.Fatalf("body = %v", cap.body)
	}
	f := cap.body["text"].(map[string]any)["format"].(map[string]any)
	if f["strict"] != true || f["schema"].(map[string]any)["type"] != "object" {
		t.Fatalf("format = %v", f)
	}
	content := cap.body["input"].([]any)[0].(map[string]any)["content"].([]any)
	if len(content) != 3 || content[0].(map[string]any)["text"] != "which?" {
		t.Fatalf("content = %v", content)
	}
	for i, url := range []string{"data:image/jpeg;base64,YQ==", "data:image/jpeg;base64,Yg=="} {
		img := content[i+1].(map[string]any)
		if img["type"] != "input_image" || img["image_url"] != url {
			t.Fatalf("picture %d = %v", i, img)
		}
	}
}

func TestLookReportsARefusal(t *testing.T) {
	for provider, body := range map[Provider]string{
		Anthropic: `{"stop_reason":"refusal","content":[],"usage":{"input_tokens":9}}`,
		OpenAI:    `{"output":[{"type":"message","content":[{"type":"refusal","refusal":"no"}]}],"usage":{"input_tokens":9}}`,
	} {
		s, _ := serve(t, 200, body, nil)
		got, u, err := look(provider, s.URL)
		if got != nil || KindOf(err) != Permanent || u.InputTokens != 9 {
			t.Errorf("%s: got %s usage %+v err %v", provider, got, u, err)
		}
	}
}
