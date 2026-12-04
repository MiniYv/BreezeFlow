package wire

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type Num int64

func (n *Num) UnmarshalJSON(raw []byte) error {
	s := strings.TrimSpace(string(raw))
	if s == "null" || s == "" {
		*n = 0
		return nil
	}
	if s[0] == '"' {
		var str string
		if err := json.Unmarshal(raw, &str); err != nil {
			return err
		}
		s = strings.TrimSpace(str)
		if s == "" {
			*n = 0
			return nil
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		f, ferr := strconv.ParseFloat(s, 64)
		if ferr != nil {
			return fmt.Errorf("not an integer: %q", s)
		}
		if f != float64(int64(f)) {
			return fmt.Errorf("not an integer: %q", s)
		}
		v = int64(f)
	}
	*n = Num(v)
	return nil
}

func (n Num) Int64() int64 { return int64(n) }

type Bool bool

func (b *Bool) UnmarshalJSON(raw []byte) error {
	s := strings.TrimSpace(string(raw))
	if s == "null" || s == "" {
		*b = false
		return nil
	}
	switch strings.ToLower(strings.Trim(s, `"`)) {
	case "true", "1":
		*b = true
	case "false", "0":
		*b = false
	default:
		return fmt.Errorf("not a boolean: %q", s)
	}
	return nil
}

func (b Bool) Bool() bool { return bool(b) }
