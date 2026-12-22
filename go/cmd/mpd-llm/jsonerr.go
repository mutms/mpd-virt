package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// decodeStrict is json.Unmarshal for a hand-written file: unknown fields are
// errors, and every error it can place names the line and shows it.
func decodeStrict(body []byte, v any) error {
	if len(bytes.TrimSpace(body)) == 0 {
		return errors.New("the file is empty; delete it, or start with {}")
	}
	// Syntax first, over the whole file: only then are the offsets reliable.
	var any any
	if err := json.Unmarshal(body, &any); err != nil {
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			return at(body, int(syntax.Offset)-1, err.Error()+hint(err.Error()))
		}
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil || err == io.EOF {
		return nil
	}
	var wrongType *json.UnmarshalTypeError
	if errors.As(err, &wrongType) {
		what := "a value here"
		if wrongType.Field != "" {
			what = fmt.Sprintf("%q", wrongType.Field)
		}
		return at(body, int(wrongType.Offset)-1, fmt.Sprintf("%s has the wrong type: %s", what, wrongType.Value))
	}
	if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		msg := "unknown field " + name
		// The decoder does not say where; a name used once is surely it.
		if bytes.Count(body, []byte(name)) == 1 {
			return at(body, bytes.Index(body, []byte(name)), msg)
		}
		return errors.New(msg)
	}
	return err
}

// hint guesses the slip behind a syntax error.
func hint(msg string) string {
	switch {
	case strings.Contains(msg, `'\n' in string`), strings.Contains(msg, `'\r' in string`):
		return ` (a missing closing " ?)`
	case strings.Contains(msg, "after object key:value pair"), strings.Contains(msg, "after array element"):
		return " (a missing comma before it?)"
	case strings.Contains(msg, "'}' looking for beginning of object key"), strings.Contains(msg, "']' looking for beginning of value"):
		return " (an extra comma before it?)"
	case strings.Contains(msg, "'/' looking for"):
		return " (JSON has no comments)"
	case strings.Contains(msg, "unexpected end"):
		return " (a missing } or ] ?)"
	}
	return ""
}

// at adds the line number, the line and a mark under the byte at pos.
func at(body []byte, pos int, msg string) error {
	pos = max(0, min(pos, len(body)-1))
	start := bytes.LastIndexByte(body[:pos], '\n') + 1
	end := len(body)
	if i := bytes.IndexByte(body[pos:], '\n'); i >= 0 {
		end = pos + i
	}
	pad := strings.Map(func(r rune) rune {
		if r == '\t' {
			return r
		}
		return ' '
	}, string(body[start:pos]))
	return fmt.Errorf("line %d: %s\n    %s\n    %s^", bytes.Count(body[:start], []byte("\n"))+1, msg,
		strings.TrimRight(string(body[start:end]), "\r"), pad)
}
