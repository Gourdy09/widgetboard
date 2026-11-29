package widgets

import "widgetboard/cmd/widgetboard/auth"

func nil2auth() *auth.Auth {
	src, _ := auth.NewStatic("admin", "pw")
	return auth.New(src)
}
