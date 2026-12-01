package core

// BrandLogo is an uploaded sign-in logo. Hash is the first 16 hex characters
// of the SHA-256 of Data and is used to bust caches.
type BrandLogo struct {
	ContentType string
	Data        []byte
	Hash        string
}

// BrandAccent is an accent colour and the shades derived from it, all
// "#rrggbb". The zero value means the default accent.
type BrandAccent struct {
	Base, Hover, Active, Text, OnAccent string
}

// Branding is what the sign-in pages show in place of Outhaul's own mark.
type Branding struct {
	Name, Message  string
	Accent         BrandAccent
	Logo, LogoDark *BrandLogo
}

// IsDefault reports whether nothing has been customised.
func (b Branding) IsDefault() bool {
	return b.Name == "" && b.Message == "" && b.Accent.Base == "" &&
		b.Logo == nil && b.LogoDark == nil
}
