package d3d

import (
	"strings"
	"testing"
)

// The HLSL namer reads HLSLCaseInsensitiveKeywords directly and looks names
// up in lowercase, so every key must already be lowercase.
func TestHLSLCaseInsensitiveKeywordsAreLowercase(t *testing.T) {
	for kw := range HLSLCaseInsensitiveKeywords {
		if kw != strings.ToLower(kw) {
			t.Errorf("keyword %q is not lowercase", kw)
		}
	}
}
