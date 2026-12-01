package branding

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode"

	"github.com/outhaul-dev/outhaul/internal/core"
)

// MaxLogoBytes is the largest logo file accepted.
const MaxLogoBytes = 256 << 10

var errLogoType = errors.New("The logo must be a PNG, JPEG, WebP or SVG image.")

// CheckLogo decides a logo's type by sniffing its bytes, never by a name or a
// label the browser sent, and refuses an SVG that could run script or fetch
// anything.
func CheckLogo(data []byte) (*core.BrandLogo, error) {
	if len(data) == 0 {
		return nil, errors.New("The logo file is empty.")
	}
	if len(data) > MaxLogoBytes {
		return nil, errors.New("The logo can be at most 256 KiB.")
	}
	ct := http.DetectContentType(data)
	switch ct {
	case "image/png", "image/jpeg", "image/webp":
	default:
		if err := checkSVG(data); err != nil {
			return nil, err
		}
		ct = "image/svg+xml"
	}
	sum := sha256.Sum256(data)
	return &core.BrandLogo{
		ContentType: ct,
		Data:        append([]byte(nil), data...),
		Hash:        hex.EncodeToString(sum[:])[:16],
	}, nil
}

func checkSVG(data []byte) error {
	bad := errors.New("That SVG can't be used: it must be a plain image with no scripts, event handlers or links to other files.")
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	root := false
	inStyle := 0
	var styleText strings.Builder
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errLogoType
		}
		switch t := tok.(type) {
		case xml.Directive:
			return bad
		case xml.ProcInst:
			if t.Target != "xml" {
				return bad
			}
		case xml.StartElement:
			name := t.Name.Local
			if !root {
				if name != "svg" {
					return errLogoType
				}
				root = true
			}
			if name == "script" || name == "foreignObject" || name == "set" || strings.HasPrefix(name, "animate") {
				return bad
			}
			if name == "style" {
				inStyle++
			}
			for _, a := range t.Attr {
				l := strings.ToLower(a.Name.Local)
				if strings.HasPrefix(l, "on") {
					return bad
				}
				if l == "href" && !strings.HasPrefix(strings.TrimSpace(a.Value), "#") {
					return bad
				}
				if l == "style" && badCSS(a.Value) {
					return bad
				}
				if strings.Contains(squash(a.Value), "javascript:") {
					return bad
				}
			}
		case xml.EndElement:
			if t.Name.Local == "style" {
				inStyle--
				if inStyle == 0 {
					if badCSS(styleText.String()) {
						return bad
					}
					styleText.Reset()
				}
			}
		case xml.CharData:
			if inStyle > 0 {
				styleText.Write(t)
			}
		}
	}
	if !root {
		return errLogoType
	}
	return nil
}

// badCSS reports style text that could fetch a file or hide a fetch: an
// import, a url(), or any backslash (CSS escapes can spell either).
func badCSS(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "@import") || strings.Contains(s, "url(") || strings.Contains(s, `\`)
}

// squash lowercases s and drops whitespace and control characters, which a
// browser ignores inside a URL scheme.
func squash(s string) string {
	return strings.Map(func(r rune) rune {
		if r <= ' ' || r == 0x7f {
			return -1
		}
		return unicode.ToLower(r)
	}, s)
}
