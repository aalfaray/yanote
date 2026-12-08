// Package language resolves the UI language (auto/es/en) and translates the few strings the
// backend shows itself (dialog titles). Spanish is the source language; en.json maps to English.
package language

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"yanote/internal/logsvc"
)

var log = logsvc.Get("languageService")

// english maps Spanish source texts to English (src/locales/en.json, shared with the page).
var english = map[string]string{}

// LoadEnglish sets the English texts (main embeds src/locales/en.json).
func LoadEnglish(data []byte) {
	m := map[string]string{}
	if err := json.Unmarshal(data, &m); err != nil {
		log.Error("en.json unreadable", err, nil)
		return
	}
	english = m
}

// Normalize keeps only known preferences.
func Normalize(v any) string {
	s, _ := v.(string)
	switch s {
	case "auto", "es", "en":
		return s
	}
	return "auto"
}

// Resolve picks es/en from the preference, else from the system languages, else English.
func Resolve(preference string, system []string) string {
	if preference == "es" || preference == "en" {
		return preference
	}
	for _, tag := range system {
		parts := strings.FieldsFunc(tag, func(r rune) bool { return r == '-' || r == '_' })
		if len(parts) == 0 {
			continue
		}
		code := strings.ToLower(parts[0])
		if code == "es" || code == "en" {
			return code
		}
	}
	return "en"
}

var placeholder = regexp.MustCompile(`\{(\d+)\}`)

// Translate returns source in the given language, with {0}, {1}… replaced by values.
func Translate(source, lang string, values ...any) string {
	text := source
	if lang == "en" {
		if t, ok := english[source]; ok && t != "" {
			text = t
		}
	}
	return placeholder.ReplaceAllStringFunc(text, func(m string) string {
		i, err := strconv.Atoi(m[1 : len(m)-1])
		if err != nil || i >= len(values) {
			return m
		}
		return toString(values[i])
	})
}

func toString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int:
		return strconv.Itoa(x)
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

// Info is what app:getLocaleInfo returns.
type Info struct {
	Preference      string   `json:"preference"`
	Language        string   `json:"language"`
	SystemLanguages []string `json:"systemLanguages"`
}

// Service binds the preference getter and the system languages.
type Service struct {
	GetPreference      func() string
	GetSystemLanguages func() []string
}

func (s *Service) Info() Info {
	pref := Normalize(s.GetPreference())
	sys := s.GetSystemLanguages()
	if sys == nil {
		sys = []string{}
	}
	return Info{Preference: pref, Language: Resolve(pref, sys), SystemLanguages: sys}
}

// T translates for the current language.
func (s *Service) T(source string, values ...any) string {
	return Translate(source, s.Info().Language, values...)
}
