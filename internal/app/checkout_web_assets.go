package app

import (
	"embed"
	"html/template"
	"io/fs"
	"net/http"
)

//go:embed checkoutui/templates/*.html checkoutui/static/*
var checkoutWebAssets embed.FS

var checkoutWebTemplates = template.Must(template.ParseFS(checkoutWebAssets, "checkoutui/templates/*.html"))

var checkoutStaticHandler = http.StripPrefix("/assets/", http.FileServer(http.FS(mustCheckoutSub(checkoutWebAssets, "checkoutui/static"))))

type checkoutWebTemplateData struct {
	ReleaseID     string
	AutoLaunch    bool
	ReturnURL     string
	BrandName     string
	LogoURL       string
	AccentColor   string
	ResultTitle   string
	ResultMessage string
}

func mustCheckoutSub(source fs.FS, directory string) fs.FS {
	sub, err := fs.Sub(source, directory)
	if err != nil {
		panic(err)
	}
	return sub
}
