package server

import (
	"strings"

	"github.com/1984vc/1984-stache/internal/store"
)

var (
	artifactScriptCDNs = []string{
		"https://esm.sh",
		"https://cdn.jsdelivr.net",
		"https://unpkg.com",
		"https://cdnjs.cloudflare.com",
		"https://cdn.tailwindcss.com",
	}
	artifactStyleCDNs = []string{
		"https://cdn.jsdelivr.net",
		"https://unpkg.com",
		"https://cdnjs.cloudflare.com",
		"https://fonts.googleapis.com",
	}
	artifactFontCDNs = []string{
		"https://fonts.gstatic.com",
		"https://cdn.jsdelivr.net",
		"https://unpkg.com",
		"https://cdnjs.cloudflare.com",
	}
	artifactConnectCDNs = []string{
		"https://esm.sh",
		"https://cdn.jsdelivr.net",
		"https://unpkg.com",
		"https://cdnjs.cloudflare.com",
	}
)

func cspFor(c store.CSP, frameAncestor string) string {
	mode := c.Mode
	if mode == "" {
		mode = "artifact"
	}
	if mode == "off" {
		return ""
	}
	if frameAncestor == "" {
		frameAncestor = "'none'"
	}

	var scripts, styles, fonts, connectSrc, imgSrc string
	switch mode {
	case "artifact":
		scripts = strings.Join(append([]string{"'self'", "'unsafe-inline'", "'unsafe-eval'", "blob:"}, artifactScriptCDNs...), " ")
		styles = strings.Join(append([]string{"'self'", "'unsafe-inline'"}, artifactStyleCDNs...), " ")
		fonts = strings.Join(append([]string{"'self'", "data:"}, artifactFontCDNs...), " ")
		connectList := append([]string{"'self'"}, artifactConnectCDNs...)
		connectList = append(connectList, c.Connect...)
		connectSrc = strings.Join(connectList, " ")
		imgList := append([]string{"'self'", "data:", "blob:", "https:"}, c.Images...)
		imgSrc = strings.Join(imgList, " ")
	case "relaxed":
		scripts = "'self' 'unsafe-inline' 'unsafe-eval'"
		styles = "'self' 'unsafe-inline'"
		fonts = "'self' data:"
		connectSrc = strings.Join(append([]string{"'self'"}, c.Connect...), " ")
		imgSrc = strings.Join(append([]string{"'self'", "data:", "blob:"}, c.Images...), " ")
	default: // strict
		scriptList := []string{"'self'"}
		for _, h := range c.ScriptHashes {
			scriptList = append(scriptList, "'"+h+"'")
		}
		scripts = strings.Join(scriptList, " ")
		styles = "'self' 'unsafe-inline'"
		fonts = "'self' data:"
		connectSrc = strings.Join(append([]string{"'self'"}, c.Connect...), " ")
		imgSrc = strings.Join(append([]string{"'self'", "data:", "blob:"}, c.Images...), " ")
	}

	return strings.Join([]string{
		"default-src 'none'",
		"script-src " + scripts,
		"style-src " + styles,
		"img-src " + imgSrc,
		"font-src " + fonts,
		"media-src 'self' blob:",
		"connect-src " + connectSrc,
		"worker-src 'self' blob:",
		"frame-src 'self'",
		"manifest-src 'self'",
		"base-uri 'none'",
		"form-action 'self'",
		"frame-ancestors " + frameAncestor,
	}, "; ")
}
