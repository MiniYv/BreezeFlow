package actionkit

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type Err struct {
	Field  string
	Reason string
}

func (e *Err) Error() string {
	if e.Field == "" {
		return e.Reason
	}
	return e.Field + ": " + e.Reason
}

type Opt func(*intRule)

type intRule struct {
	min      int64
	max      int64
	hasMin   bool
	hasMax   bool
	allowNeg bool
}

func Min(v int64) Opt { return func(r *intRule) { r.min, r.hasMin = v, true } }

func Max(v int64) Opt { return func(r *intRule) { r.max, r.hasMax = v, true } }

func Positive() Opt { return func(r *intRule) { r.min, r.hasMin = 1, true } }

func NonNegative() Opt { return func(r *intRule) { r.min, r.hasMin = 0, true } }

func AllowNegative() Opt { return func(r *intRule) { r.allowNeg = true } }

type Builder struct {
	params map[string]json.RawMessage
	errs   []*Err
}

func New(params map[string]json.RawMessage) *Builder {
	if params == nil {
		params = map[string]json.RawMessage{}
	}
	return &Builder{params: params}
}

func (b *Builder) Failed() bool { return len(b.errs) > 0 }

func (b *Builder) Errors() []*Err { return b.errs }

func (b *Builder) Error() string {
	if len(b.errs) == 0 {
		return ""
	}
	first := b.errs[0].Error()
	if len(b.errs) == 1 {
		return first
	}
	return fmt.Sprintf("%s (and %d more)", first, len(b.errs)-1)
}

func (b *Builder) addErr(field, reason string) {
	b.errs = append(b.errs, &Err{Field: field, Reason: reason})
}

func (b *Builder) Has(name string) bool {
	raw, ok := b.params[name]
	if !ok {
		return false
	}
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null"
}

func (b *Builder) rawOf(name string) (json.RawMessage, bool) {
	if !b.Has(name) {
		return nil, false
	}
	return b.params[name], true
}

func (b *Builder) Int(name string, opts ...Opt) (v int64, present bool) {
	raw, ok := b.rawOf(name)
	if !ok {
		return 0, false
	}
	parsed, err := parseInt(raw)
	if err != nil {
		b.addErr(name, err.Error())
		return 0, true
	}
	rule := &intRule{}
	for _, o := range opts {
		o(rule)
	}
	if parsed < 0 && !rule.allowNeg {
		b.addErr(name, "must not be negative")
		return 0, true
	}
	if rule.hasMin && parsed < rule.min {
		b.addErr(name, fmt.Sprintf("must be >= %d", rule.min))
		return 0, true
	}
	if rule.hasMax && parsed > rule.max {
		b.addErr(name, fmt.Sprintf("must be <= %d", rule.max))
		return 0, true
	}
	return parsed, true
}

func (b *Builder) IntDefault(name string, def int64, opts ...Opt) int64 {
	if v, ok := b.Int(name, opts...); ok {
		return v
	}
	return def
}

func (b *Builder) Str(name string) (string, bool) {
	raw, ok := b.rawOf(name)
	if !ok {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		b.addErr(name, "must be a string")
		return "", true
	}
	return s, true
}

func (b *Builder) BoolDefault(name string, def bool) bool {
	raw, ok := b.rawOf(name)
	if !ok {
		return def
	}
	s := strings.ToLower(strings.Trim(strings.TrimSpace(string(raw)), `"`))
	switch s {
	case "true", "1":
		return true
	case "false", "0":
		return false
	}
	b.addErr(name, "must be a boolean")
	return def
}

func (b *Builder) Message(name string) (json.RawMessage, bool) {
	raw, ok := b.rawOf(name)
	if !ok {
		b.addErr(name, "is required")
		return nil, false
	}
	return raw, true
}

func (b *Builder) Required(name string) bool {
	if b.Has(name) {
		return true
	}
	b.addErr(name, "is required")
	return false
}

func (b *Builder) ExactlyOne(names ...string) {
	n := 0
	for _, name := range names {
		if b.Has(name) {
			n++
		}
	}
	if n != 1 {
		b.addErr("", fmt.Sprintf("exactly one of %s is required", strings.Join(names, ", ")))
	}
}

func (b *Builder) AtMostOne(names ...string) {
	n := 0
	for _, name := range names {
		if b.Has(name) {
			n++
		}
	}
	if n > 1 {
		b.addErr("", fmt.Sprintf("at most one of %s is allowed", strings.Join(names, ", ")))
	}
}

func parseInt(raw json.RawMessage) (int64, error) {
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return 0, fmt.Errorf("is required")
	}
	if s[0] == '"' {
		var str string
		if err := json.Unmarshal(raw, &str); err != nil {
			return 0, fmt.Errorf("must be an integer")
		}
		s = strings.TrimSpace(str)
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("must be an integer")
	}
	return v, nil
}
