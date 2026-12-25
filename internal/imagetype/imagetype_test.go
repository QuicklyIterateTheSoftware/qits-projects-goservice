package imagetype_test

import (
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/imagetype"
)

func TestSniff(t *testing.T) {
	for in, want := range map[string]string{
		"\x89PNG\r\n\x1a\nrest":                     imagetype.PNG,
		"\xFF\xD8\xFF\xE0rest":                      imagetype.JPEG,
		"GIF87a....":                                imagetype.GIF,
		"GIF89a....":                                imagetype.GIF,
		"RIFF\x10\x00\x00\x00WEBPVP8 ":              imagetype.WebP,
		"RIFF\x10\x00\x00\x00WAVEfmt ":              "",
		"<svg xmlns='http://www.w3.org/2000/svg'/>": "",
		"plain text":                                "",
		"\x89PNG":                                   "",
		"GIF8":                                      "",
		"":                                          "",
	} {
		if got := imagetype.Sniff([]byte(in)); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestDecode(t *testing.T) {
	for in, want := range map[string]string{"aGk=": "hi", "aGk": "hi", "aGVsbG8=": "hello"} {
		if got, ok := imagetype.Decode(in); !ok || string(got) != want {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"aGk=\n", "aG\r\nk=", "a", "aGk==", "!!!!"} {
		if _, ok := imagetype.Decode(in); ok {
			t.Errorf("%q decoded", in)
		}
	}
}
