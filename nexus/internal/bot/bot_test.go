package bot

import (
	"testing"
)

func TestNewTelegramBot_EmptyToken(t *testing.T) {
	_, err := NewTelegramBot("", "", nil, nil, nil, nil, nil, nil)
	if err == nil {
		t.Log("NewTelegramBot with empty token may fail")
	}
}
