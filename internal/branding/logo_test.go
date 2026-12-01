package branding

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
)

func TestCheckLogoSniffsBytes(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	var p, j bytes.Buffer
	if err := png.Encode(&p, img); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&j, img, nil); err != nil {
		t.Fatal(err)
	}
	l, err := CheckLogo(p.Bytes())
	if err != nil || l.ContentType != "image/png" || len(l.Hash) != 16 {
		t.Fatalf("png: %+v, %v", l, err)
	}
	l, err = CheckLogo(j.Bytes())
	if err != nil || l.ContentType != "image/jpeg" {
		t.Fatalf("jpeg: %+v, %v", l, err)
	}
	if _, err := CheckLogo([]byte("<html><body>hi")); err == nil {
		t.Fatal("html accepted")
	}
	big := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, MaxLogoBytes)...)
	if _, err := CheckLogo(big); err == nil {
		t.Fatal("oversize accepted")
	}
	if _, err := CheckLogo(nil); err == nil {
		t.Fatal("empty accepted")
	}
}

func TestCheckLogoWebP(t *testing.T) {
	w := []byte("RIFF\x1a\x00\x00\x00WEBPVP8 \x0e\x00\x00\x000123456789abcd")
	l, err := CheckLogo(w)
	if err != nil || l.ContentType != "image/webp" {
		t.Fatalf("%+v, %v", l, err)
	}
}

func TestCheckLogoSVG(t *testing.T) {
	const ns = `xmlns="http://www.w3.org/2000/svg"`
	ok := []string{
		`<svg ` + ns + `><circle r="4"/></svg>`,
		`<?xml version="1.0"?><svg ` + ns + `><use href="#a"/></svg>`,
	}
	for _, s := range ok {
		l, err := CheckLogo([]byte(s))
		if err != nil || l.ContentType != "image/svg+xml" {
			t.Errorf("%q: %+v, %v", s, l, err)
		}
	}
	bad := []string{
		`<svg ` + ns + `><script>alert(1)</script></svg>`,
		`<svg ` + ns + `><circle onload="x"/></svg>`,
		`<svg ` + ns + `><foreignObject/></svg>`,
		`<svg ` + ns + `><style>@import url(x)</style></svg>`,
		`<svg ` + ns + `><style>a{fill:url(http://x)}</style></svg>`,
		`<svg ` + ns + `><use href="http://x/a.svg#a"/></svg>`,
		`<svg ` + ns + ` xmlns:xlink="http://www.w3.org/1999/xlink"><use xlink:href="data:image/svg+xml,x"/></svg>`,
		`<html ` + ns + `><body/></html>`,
		`<svg ` + ns + `><circle r="4"></svg>`,
		strings.Repeat(" ", 10),
		`<svg ` + ns + `><style>@import u<!---->rl(http://x)</style></svg>`,
		`<svg ` + ns + `><style>u<![CDATA[rl(http://x)]]></style></svg>`,
		`<svg ` + ns + `><style>a{fill:\75rl(http://x)}</style></svg>`,
		`<svg ` + ns + `><style>@\69mport "x";</style></svg>`,
		`<!DOCTYPE svg [<!ENTITY a "b">]><svg ` + ns + `/>`,
		`<?xml-stylesheet href="http://x/a.css"?><svg ` + ns + `/>`,
		`<svg ` + ns + `><set attributeName="href" to="http://x"/></svg>`,
		`<svg ` + ns + `><animateTransform attributeName="x"/></svg>`,
		`<svg ` + ns + `><circle style="fill:url(http://x)"/></svg>`,
		`<svg ` + ns + `><circle style="fill:\75rl(x)"/></svg>`,
		`<svg ` + ns + `><a href="java&#9;script:alert(1)"><circle r="1"/></a></svg>`,
		`<svg ` + ns + `><a xlink:href="java&#10;script:x" xmlns:xlink="http://www.w3.org/1999/xlink"/></svg>`,
	}
	if _, err := CheckLogo([]byte(`<svg ` + ns + `><circle style="fill:#123"/></svg>`)); err != nil {
		t.Errorf("plain style attribute refused: %v", err)
	}
	for _, s := range bad {
		if _, err := CheckLogo([]byte(s)); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}
