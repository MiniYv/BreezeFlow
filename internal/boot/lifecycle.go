package boot

import (
	"fmt"
	"os/exec"
	"runtime"
)

func openBrowser(url string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("cmd", "/c", "start", "", url).Start()
	case "darwin":
		return exec.Command("open", url).Start()
	default:
		return exec.Command("xdg-open", url).Start()
	}
}

func (a *App) WebUIURL() string {
	if a.Web == nil {
		return ""
	}
	return a.Web.URL()
}

func (a *App) TokenHint() string {
	if a.Web == nil {
		return ""
	}
	return fmt.Sprintf("WebUI token: %s", a.Web.Token())
}
