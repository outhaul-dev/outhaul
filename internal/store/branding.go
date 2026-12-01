package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/outhaul-dev/outhaul/internal/core"
)

const (
	keyBrandName     = "branding_name"
	keyBrandMessage  = "branding_message"
	keyBrandAccent   = "branding_accent"
	keyBrandLogo     = "branding_logo"
	keyBrandLogoDark = "branding_logo_dark"
)

// logoHashRE is what branding.CheckLogo produces; the hash goes into a page's
// address, so a stored value is held to it.
var logoHashRE = regexp.MustCompile(`^[0-9a-f]{16}$`)

func encodeLogo(l *core.BrandLogo) string {
	return l.ContentType + "\n" + l.Hash + "\n" + base64.StdEncoding.EncodeToString(l.Data)
}

// decodeLogo returns nil for a malformed value, so a bad row never breaks the
// sign-in page.
func decodeLogo(v string) *core.BrandLogo {
	parts := strings.SplitN(v, "\n", 3)
	if len(parts) != 3 || parts[0] == "" || !logoHashRE.MatchString(parts[1]) {
		return nil
	}
	data, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil || len(data) == 0 {
		return nil
	}
	return &core.BrandLogo{ContentType: parts[0], Hash: parts[1], Data: data}
}

// GetBranding returns the stored sign-in branding. Malformed accent or logo
// rows are ignored.
func (s *Store) GetBranding(ctx context.Context) (core.Branding, error) {
	var b core.Branding
	get := func(key string) (string, error) {
		v, _, err := s.GetSetting(ctx, key)
		return v, err
	}
	var err error
	if b.Name, err = get(keyBrandName); err != nil {
		return core.Branding{}, err
	}
	if b.Message, err = get(keyBrandMessage); err != nil {
		return core.Branding{}, err
	}
	v, err := get(keyBrandAccent)
	if err != nil {
		return core.Branding{}, err
	}
	if v != "" {
		var a core.BrandAccent
		if json.Unmarshal([]byte(v), &a) == nil {
			b.Accent = a
		}
	}
	if v, err = get(keyBrandLogo); err != nil {
		return core.Branding{}, err
	}
	b.Logo = decodeLogo(v)
	if v, err = get(keyBrandLogoDark); err != nil {
		return core.Branding{}, err
	}
	b.LogoDark = decodeLogo(v)
	return b, nil
}

// SaveBranding stores b in one transaction; an empty field deletes its key.
func (s *Store) SaveBranding(ctx context.Context, b core.Branding) error {
	vals := map[string]string{
		keyBrandName:    b.Name,
		keyBrandMessage: b.Message,
	}
	if b.Accent != (core.BrandAccent{}) {
		j, err := json.Marshal(b.Accent)
		if err != nil {
			return err
		}
		vals[keyBrandAccent] = string(j)
	} else {
		vals[keyBrandAccent] = ""
	}
	vals[keyBrandLogo], vals[keyBrandLogoDark] = "", ""
	if b.Logo != nil {
		vals[keyBrandLogo] = encodeLogo(b.Logo)
	}
	if b.LogoDark != nil {
		vals[keyBrandLogoDark] = encodeLogo(b.LogoDark)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, v := range vals {
		if v == "" {
			_, err = tx.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, k)
		} else {
			_, err = tx.ExecContext(ctx,
				`INSERT INTO settings (key, value) VALUES (?, ?)
				 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, v)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ClearBranding deletes every branding setting and nothing else.
func (s *Store) ClearBranding(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM settings WHERE key LIKE 'branding\_%' ESCAPE '\'`)
	return err
}
