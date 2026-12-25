// Package imagetype reads what an uploaded image is from its bytes, never from
// a name or a declared type, and decodes the base64 an upload carries. The
// image store (internal/images) and the refinement prompt images
// (internal/refinement) share it; each keeps its own list of the types it
// accepts.
package imagetype

import (
	"encoding/base64"
	"strings"
)

// The types Sniff recognises.
const (
	PNG  = "image/png"
	JPEG = "image/jpeg"
	GIF  = "image/gif"
	WebP = "image/webp"
)

// Sniff is the image type b starts with: PNG, JPEG, GIF (87a or 89a) or WebP
// (a RIFF container of WEBP); "" for anything else, SVG and text included.
func Sniff(b []byte) string {
	switch {
	case len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n":
		return PNG
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return JPEG
	case len(b) >= 6 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a"):
		return GIF
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return WebP
	}
	return ""
}

// Decode is Java's basic Base64 decoder: the standard alphabet, padding
// optional but correct when present, no line breaks. ok is false for anything
// else.
func Decode(data string) (_ []byte, ok bool) {
	enc := base64.RawStdEncoding
	if strings.HasSuffix(data, "=") {
		enc = base64.StdEncoding
	}
	raw, err := enc.DecodeString(data)
	if err != nil || strings.ContainsAny(data, "\r\n") {
		return nil, false
	}
	return raw, true
}

// SandboxCSP is the policy an uploaded image or a dossier figure is served
// under (Java DossierAssetContent.SANDBOX_CSP): nothing in it runs.
const SandboxCSP = "sandbox; default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'"
