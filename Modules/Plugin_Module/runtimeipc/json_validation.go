package runtimeipc

import (
	"bytes"
	"encoding/json"
	"io"
)

const maxJSONDepth = 32

func validateJSONStructure(payload []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.UseNumber()
	root, err := decoder.Token()
	if err != nil {
		return ErrInvalidMessage
	}
	if err := walkJSONValue(decoder, root, 0); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return ErrInvalidMessage
	}
	return nil
}

func walkJSONValue(decoder *json.Decoder, token json.Token, depth int) error {
	if depth > maxJSONDepth {
		return ErrInvalidMessage
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delimiter {
	case '{':
		seen := make(map[string]struct{})
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return ErrInvalidMessage
			}
			key, ok := keyToken.(string)
			if !ok {
				return ErrInvalidMessage
			}
			if _, exists := seen[key]; exists {
				return ErrInvalidMessage
			}
			seen[key] = struct{}{}
			value, err := decoder.Token()
			if err != nil {
				return ErrInvalidMessage
			}
			if err := walkJSONValue(decoder, value, depth+1); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil || closing != json.Delim('}') {
			return ErrInvalidMessage
		}
	case '[':
		for decoder.More() {
			value, err := decoder.Token()
			if err != nil {
				return ErrInvalidMessage
			}
			if err := walkJSONValue(decoder, value, depth+1); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil || closing != json.Delim(']') {
			return ErrInvalidMessage
		}
	default:
		return ErrInvalidMessage
	}
	return nil
}
