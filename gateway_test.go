package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFlattenSingleUserMessage(t *testing.T) {
	value, err := flattenMessages([]incomingMessage{{
		Role:    "user",
		Content: json.RawMessage(`"hello"`),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if value != "hello" {
		t.Fatalf("unexpected prompt: %q", value)
	}
}

func TestFlattenConversationAndRejectImages(t *testing.T) {
	value, err := flattenMessages([]incomingMessage{
		{Role: "system", Content: json.RawMessage(`"Be concise."`)},
		{Role: "assistant", Content: json.RawMessage(`"Earlier answer"`)},
		{Role: "user", Content: json.RawMessage(`"Follow-up"`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"System:\nBe concise.", "Assistant:\nEarlier answer", "User:\nFollow-up"} {
		if !strings.Contains(value, expected) {
			t.Fatalf("prompt %q does not contain %q", value, expected)
		}
	}
	_, err = flattenMessages([]incomingMessage{{
		Role:    "user",
		Content: json.RawMessage(`[{"type":"image_url","image_url":{"url":"data:image/png;base64,x"}}]`),
	}})
	if err == nil || !strings.Contains(err.Error(), "image input") {
		t.Fatalf("expected image rejection, got %v", err)
	}
}

func TestUsageDeltaAndFinishMapping(t *testing.T) {
	var frame map[string]any
	if err := json.Unmarshal([]byte(`{
		"type":"message_update",
		"usage":{"input":18,"output":2,"cacheRead":100,"cacheWrite":3,"totalTokens":123},
		"assistantMessageEvent":{"type":"text_delta","delta":"OK"}
	}`), &frame); err != nil {
		t.Fatal(err)
	}
	usage := usageFromFrame(frame)
	if usage == nil || usage.PromptTokens != 121 || usage.CompletionTokens != 2 || usage.TotalTokens != 123 {
		t.Fatalf("unexpected usage: %#v", usage)
	}
	deltas := deltasFromFrame(frame, false)
	if len(deltas) != 1 || deltas[0]["content"] != "OK" {
		t.Fatalf("unexpected deltas: %#v", deltas)
	}
	turnEnd := map[string]any{"type": "turn_end", "message": map[string]any{"stopReason": "length"}}
	if finishReasonFromFrame(turnEnd, "stop") != "length" {
		t.Fatal("length stop reason was not mapped")
	}
}

func TestExtractHiddenInputsAndUUID(t *testing.T) {
	html := `<input value="abc" id="uuid"><input id='enc' value='xyz'><input value="" id="other">`
	values := extractInputValues(html)
	if values["uuid"] != "abc" || values["enc"] != "xyz" {
		t.Fatalf("unexpected inputs: %#v", values)
	}
	id := newUUID()
	if len(id) != 36 || strings.Count(id, "-") != 4 {
		t.Fatalf("unexpected UUID: %q", id)
	}
}
