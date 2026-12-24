//go:build !windows

package pcui

import "errors"

var errUnsupported = errors.New("电脑屏幕操作目前只支持 Windows 系统")

func platformScreenSize() (int, int, error) { return 0, 0, errUnsupported }

func platformStatus() (string, error)        { return "", errUnsupported }
func platformWindows() ([]WindowInfo, error) { return nil, errUnsupported }

func platformTree(window string, maxElems, maxDepth int) ([]TreeElem, string, error) {
	return nil, "", errUnsupported
}

func platformScreenshot(window string) ([]byte, int, int, int, int, string, error) {
	return nil, 0, 0, 0, 0, "", errUnsupported
}

func platformClick(window string, x, y int, button string, useSys bool) error {
	return errUnsupported
}
func platformDrag(window string, x, y, toX, toY, ms int, useSys bool) error {
	return errUnsupported
}
func platformScroll(window string, x, y int, down bool, ticks int) error {
	return errUnsupported
}
func platformType(window, text string, useSys bool) error { return errUnsupported }
func platformKey(window, spec string, useSys bool) error  { return errUnsupported }
func platformActivate(window string) (string, error)      { return "", errUnsupported }
func platformOpen(target string) error                    { return errUnsupported }
