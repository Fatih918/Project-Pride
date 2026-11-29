package runtimeattachment

import (
	"encoding/hex"
	"strings"
)

const maxExecutableBytes = 128 * 1024 * 1024

func validSHA256(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
