package main

import (
	"strings"
	"testing"
)

func TestDecodeStrictSaysWhere(t *testing.T) {
	for body, want := range map[string]string{
		"{\n  \"models\": {},\n  \"loras: {}\n}":                         "(a missing closing \" ?)\n      \"loras: {}\n                ^",
		"{\n\t\"models\": {}\n\t\"loras\": {}\n}":                        "line 3: invalid character '\"' after object key:value pair (a missing comma before it?)\n    \t\"loras\": {}\n    \t^",
		"{\n  \"models\": {},\n}":                                        "line 3: invalid character '}' looking for beginning of object key string (an extra comma before it?)\n    }\n    ^",
		"{\n  \"models\": {\"rules\": {\"*\": {\"deny\": [\"a\",]}}}\n}": "(an extra comma before it?)",
		"{\n  // no\n}":          "line 2: invalid character '/' looking for beginning of object key string (JSON has no comments)",
		"{\n  \"models\": {\n":   "line 2: unexpected end of JSON input (a missing } or ] ?)",
		"{}\n{}":                 "line 2: invalid character '{' after top-level value",
		"{\n  \"modles\": {}\n}": "line 2: unknown field \"modles\"\n      \"modles\": {}\n      ^",
		"{\n  \"models\": {\"rules\": {\"*\": {\n    \"deny\": \"a\"}}}\n}":       "line 3: \"models.rules.",
		"{\"loras\": {\"paths\": {\"a\": {\"path\": \"/x\", \"steps\": \"8\"}}}}": "LoRA {\"path\": \"/x\", \"steps\": \"8\"}: \"steps\" has the wrong type: string",
		" \n": "the file is empty",
	} {
		var c llmConfig
		err := decodeStrict([]byte(body), &c)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\ngot:  %v\nwant: %s", body, err, want)
		}
	}
}
