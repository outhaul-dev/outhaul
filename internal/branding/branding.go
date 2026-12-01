// Package branding validates the sign-in page branding an admin enters.
package branding

import (
	"errors"
	"strings"
	"unicode/utf8"
)

const (
	maxNameRunes    = 60
	maxMessageRunes = 500
)

// CheckName trims the display name. An empty name means the default.
func CheckName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxNameRunes {
		return "", errors.New("The display name can be at most 60 characters.")
	}
	return s, nil
}

// CheckMessage trims the message and normalises line breaks to \n.
func CheckMessage(s string) (string, error) {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxMessageRunes {
		return "", errors.New("The message can be at most 500 characters.")
	}
	return s, nil
}
