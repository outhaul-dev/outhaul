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
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errLogoType
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if !root {
				if name != "svg" {
					return errLogoType
				}
				root = true
			}
			if name == "script" || name == "foreignObject" {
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
				if strings.Contains(strings.ToLower(a.Value), "javascript:") {
					return bad
				}
			}
		case xml.EndElement:
			if t.Name.Local == "style" {
				inStyle--
			}
		case xml.CharData:
			if inStyle > 0 {
				s := strings.ToLower(string(t))
				if strings.Contains(s, "@import") || strings.Contains(s, "url(") {
					return bad
				}
			}
		}
	}
	if !root {
		return errLogoType
	}
	return nil
}
