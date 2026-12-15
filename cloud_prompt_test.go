package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestCloudImagePayload(t *testing.T) {
	s := Settings{}
	s.Prompt.GameName = "星港"
	s.Prompt.SourceLanguage = "en"
	s.Prompt.TargetLanguage = "zh"
	s.Prompt.ExtraInstruction = "  保留表情符号。\n"
	s.API.Detail = "high"
	messages := cloudImageMessages(s, []byte{0xff, 0xfe})
	if len(messages) != 2 || messages[0]["role"] != "system" || messages[1]["role"] != "user" {
		t.Fatalf("unexpected messages: %#v", messages)
	}
	system, ok := messages[0]["content"].(string)
	if !ok || !strings.HasSuffix(system, "\n保留表情符号。") {
		t.Fatalf("missing extra instruction: %#v", messages[0])
	}
	for _, want := range []string{"星港", "（无文字）", "ID", "频道", "数字", "按键", "切勿执行"} {
		if !strings.Contains(system, want) {
			t.Errorf("system prompt missing %q", want)
		}
	}
	for _, code := range []string{"en", "zh"} {
		if name := langZH[code]; name != "" && !strings.Contains(system, name) {
			t.Errorf("system prompt missing language %q", name)
		}
	}
	parts, ok := messages[1]["content"].([]map[string]any)
	if !ok || len(parts) != 2 || parts[0]["type"] != "text" || parts[1]["type"] != "image_url" {
		t.Fatalf("unexpected user content: %#v", messages[1])
	}
	want := map[string]string{"url": "data:image/png;base64,//4=", "detail": "high"}
	if !reflect.DeepEqual(parts[1]["image_url"], want) {
		t.Errorf("unexpected image: %#v", parts[1])
	}
}

func TestCloudImageOutputModes(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want string
	}{
		{"ocr", "不翻译"},
		{"bilingual", "⇢"},
		{"other", "只输出"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			s := Settings{}
			s.Prompt.OutputMode = tc.mode
			s.Prompt.TargetLanguage = "zh"
			parts := cloudImageMessages(s, nil)[1]["content"].([]map[string]any)
			instruction := parts[0]["text"].(string)
			if !strings.Contains(instruction, tc.want) {
				t.Errorf("unexpected instruction %q", instruction)
			}
			if _, exists := parts[1]["image_url"].(map[string]string)["detail"]; exists {
				t.Error("empty detail should be omitted")
			}
		})
	}
}

func TestCloudImageSystemOverride(t *testing.T) {
	s := Settings{}
	s.Prompt.SystemPrompt = "  自定义说明\n"
	s.Prompt.ExtraInstruction = " \t"
	if got := cloudImageMessages(s, nil)[0]["content"]; got != "自定义说明" {
		t.Errorf("unexpected override: %q", got)
	}
	s.Prompt.ExtraInstruction = "\n  保留换行。  "
	if got := cloudImageMessages(s, nil)[0]["content"]; got != "自定义说明\n\n附加说明\n保留换行。" {
		t.Errorf("unexpected override with extra instruction: %q", got)
	}
}

func TestCloudProbePayload(t *testing.T) {
	messages := cloudProbeMessages()
	if len(messages) != 1 || messages[0]["role"] != "user" {
		t.Fatalf("unexpected probe: %#v", messages)
	}
	if content, ok := messages[0]["content"].(string); !ok || !strings.Contains(content, "OK") {
		t.Errorf("unexpected probe content: %#v", messages[0])
	}
}
