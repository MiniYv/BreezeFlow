package onebot

import (
	"testing"
	"time"
)

func TestFormatUptime(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{42 * time.Second, "42秒"},
		{2*time.Hour + 3*time.Minute, "2小时3分钟"},
		{25*time.Hour + 4*time.Minute, "1天1小时4分钟"},
	}
	for _, tc := range cases {
		if got := formatUptime(tc.d); got != tc.want {
			t.Errorf("formatUptime(%s)=%q want %q", tc.d, got, tc.want)
		}
	}
}
