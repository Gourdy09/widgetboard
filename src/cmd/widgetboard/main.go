package main

import (
	"errors"
	"flag"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"time"

	"widgetboard/cmd/widgetboard/admin"
	"widgetboard/cmd/widgetboard/auth"
	"widgetboard/cmd/widgetboard/dashboard"
	"widgetboard/cmd/widgetboard/widgets"
	"widgetboard/static"
	"widgetboard/web"
)

// version is WidgetBoard's own version (set at build time with -ldflags "-X main.version=1.2.3").
// Widgets compare it with requires.min_widgetboard.
var version = "0.1.0"

type PageData struct {
	Message string
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// credentials returns the admin login source: <data>/admin.json when it exists (written by `setup` or
// by the Settings page), otherwise the user name and password from flags or the environment.
func credentials(dataDir, user, pass string) (auth.Source, error) {
	fallback, err := auth.NewStatic(user, pass)
	if err != nil {
		return nil, err
	}
	file := auth.NewFileSource(dataDir)
	if auth.Exists(dataDir) {
		if _, err := file.Current(); err != nil {
			return nil, fmt.Errorf("%s: %w", auth.CredentialsPath(dataDir), err)
		}
	} else if user == "admin" && pass == "admin" {
		fmt.Println("WARNING: using the default admin login (admin / admin). Run `setup init`, or set WIDGETBOARD_ADMIN_USER and WIDGETBOARD_ADMIN_PASS.")
	}
	return auth.Layered{File: file, Fallback: fallback}, nil
}

func main() {
	dataDir := flag.String("data", envOr("WIDGETBOARD_DATA", "data"), "directory where the layout, installed widgets and settings live")
	addr := flag.String("addr", envOr("WIDGETBOARD_ADDR", ":8080"), "address to listen on")
	adminUser := flag.String("admin-user", envOr("WIDGETBOARD_ADMIN_USER", "admin"), "admin username (used only when no admin.json exists)")
	adminPass := flag.String("admin-pass", envOr("WIDGETBOARD_ADMIN_PASS", "admin"), "admin password (used only when no admin.json exists)")
	registryURL := flag.String("registry-url", envOr("WIDGETBOARD_REGISTRY_URL", ""), "community registry URL (default: the official registry); for mirrors and development")
	packageBase := flag.String("package-base", envOr("WIDGETBOARD_PACKAGE_BASE", ""), "where widget package files are fetched from (default: https://raw.githubusercontent.com)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}

	src, err := credentials(*dataDir, *adminUser, *adminPass)
	if err != nil {
		log.Fatal(err)
	}

	// Parse both admin.html and dashboard.html from web/
	t, err := template.ParseFS(web.Templates, "*.html")
	if err != nil {
		log.Fatal(err)
	}
	render := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if err := t.ExecuteTemplate(w, name, PageData{}); err != nil {
				fmt.Println(err)
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
		}
	}

	a := auth.New(src)
	layout := dashboard.NewStore(*dataDir)
	wm, err := widgets.New(widgets.Config{DataDir: *dataDir, HostVersion: version, RegistryURL: *registryURL, RawBase: *packageBase, Static: static.Files})
	if err != nil {
		log.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(static.Files))))
	mux.HandleFunc("/", render("dashboard.html"))
	mux.HandleFunc("/admin", render("admin.html"))

	mux.HandleFunc("/api/login", a.LoginHandler)
	mux.HandleFunc("/api/logout", a.LogoutHandler)
	mux.HandleFunc("/api/session", a.SessionHandler)
	mux.HandleFunc("/api/layout", layout.Handler(a))
	mux.HandleFunc("/api/admin/password", admin.PasswordHandler(a, *dataDir))
	wm.Register(mux, a)

	srv := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      120 * time.Second, // an install downloads up to 25 files
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	fmt.Printf("WidgetBoard %s listening on %s (data in %s)\n", version, *addr, *dataDir)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
