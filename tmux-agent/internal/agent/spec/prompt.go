package spec

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode"
)

// noPromptKey is the PromptKey of a prompt with no text: in a receipt, the
// agent did not tell the text.
const noPromptKey = "-"

// PromptKey names a prompt's text for its receipt: a hash of the text
// without its white space, which an input box may change (noPromptKey for none).
func PromptKey(text string) string {
	text = strings.Join(strings.FieldsFunc(text, unicode.IsSpace), "")
	if text == "" {
		return noPromptKey
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}
