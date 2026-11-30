package auditlog

import (
	"encoding/json"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxAuthorizationUserReasonBytes caps the reason_user an authorization filter gives callers.
	MaxAuthorizationUserReasonBytes = 512
	// MaxAuthorizationAdminReasonBytes caps the reason_admin an authorization filter records.
	MaxAuthorizationAdminReasonBytes = 2048
)

// PlainReason returns an authorization filter's reason as plain, single-line text: control and
// format characters (which can disguise text) are dropped and runs of whitespace become one
// space. It is cut to at most limit bytes on a UTF-8 boundary, with "…" marking a cut.
func PlainReason(text string, limit int) string {
	return truncateReason(plainReason(text), limit)
}

// AuthorizationReason returns the display text of an AuthZEN context reason field such as
// reason_user or reason_admin. AuthZEN 1.0 shows these as either a string or an object of
// language-tagged strings ({"en-403": "..."}). For an object, the "en" entry is used, or else
// the first tag starting with "en-" in sorted order. The text is made plain and single-line,
// and cut to at most limit bytes on a UTF-8 boundary, with "…" marking a cut. It returns ""
// when there is no usable reason.
func AuthorizationReason(raw json.RawMessage, limit int) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		var localized map[string]string
		if json.Unmarshal(raw, &localized) != nil {
			return ""
		}
		if value, ok := localized["en"]; ok {
			text = value
		} else {
			tags := make([]string, 0, len(localized))
			for tag := range localized {
				if strings.HasPrefix(strings.ToLower(tag), "en-") {
					tags = append(tags, tag)
				}
			}
			if len(tags) == 0 {
				return ""
			}
			sort.Strings(tags)
			text = localized[tags[0]]
		}
	}
	return truncateReason(plainReason(text), limit)
}

// AuthorizationContextReason returns the display text of one reason field of an AuthZEN
// context object, or "" when the context isn't an object or has no usable value for it.
func AuthorizationContextReason(context json.RawMessage, field string, limit int) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(context, &fields) != nil {
		return ""
	}
	return AuthorizationReason(fields[field], limit)
}

func plainReason(text string) string {
	text = strings.ToValidUTF8(text, "�")
	var b strings.Builder
	b.Grow(len(text))
	space := false
	for _, r := range text {
		if unicode.Is(unicode.Cf, r) {
			continue
		}
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			if !space {
				b.WriteByte(' ')
				space = true
			}
			continue
		}
		b.WriteRune(r)
		space = false
	}
	return strings.TrimSpace(b.String())
}

func truncateReason(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	const ellipsis = "…"
	cut := limit - len(ellipsis)
	if cut <= 0 {
		return ""
	}
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return strings.TrimSpace(text[:cut]) + ellipsis
}
