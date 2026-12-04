//go:build windows

package boot

import "obrt/internal/winconsole"

// enableUTF8Console switches the attached console to UTF-8 so Chinese and
// emoji output from the host bridge does not turn into mojibake.
func enableUTF8Console() {
	winconsole.Force()
}
