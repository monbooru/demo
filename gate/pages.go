package main

import (
	_ "embed"
	"html/template"
	"log"
	"net/http"
)

const head = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<link rel="icon" type="image/png" href="/.demo/favicon.png">
<style>
:root{color-scheme:dark}
*{box-sizing:border-box}
body{margin:0;min-height:100vh;background:#141414;color:#e6e6e6;font:17px/1.55 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:640px;margin:0 auto;padding:clamp(32px,8vh,96px) 20px 48px}
h1{margin:0 0 8px;font-size:clamp(32px,6vw,44px);line-height:1.1;color:#fff}
h1 span{color:#ff6b8b}
p{color:#cfcfcf}
a{color:#ff8aa3}
button{font:inherit;font-weight:600;color:#fff;background:#b3244a;border:0;border-radius:6px;padding:14px 28px;min-height:48px;cursor:pointer}
button:hover{background:#cc2d57}
button:focus-visible,a:focus-visible{outline:2px solid #ff8aa3;outline-offset:3px}
.small{font-size:15px;color:#9a9a9a}
.note{border-left:3px solid #b3244a;padding:4px 14px;margin:20px 0}
footer{margin-top:40px;font-size:15px;color:#9a9a9a}
footer a{margin-right:16px}
</style>
`

var startTmpl = template.Must(template.New("start").Parse(head + `{{if eq .State "full"}}<meta http-equiv="refresh" content="30">
{{end}}<title>monbooru demo</title>
</head>
<body>
<main>
<h1>mon<span>booru</span> demo</h1>
<p>Try monbooru in your browser, on a sample gallery.</p>
{{if eq .State "open"}}<form method="post" action="{{.Action}}"><button type="submit">Start the demo</button></form>
<p class="small">A demo ends after {{.Idle}} minutes without a click, or {{.Life}} minutes in all.</p>
{{else if eq .State "full"}}<p class="note">The demo is full right now. This page tries again every 30 seconds.</p>
{{else}}<p class="note">The demo is closed for a while. Come back later.</p>
{{end}}<footer><a href="https://github.com/monbooru/monbooru">GitHub</a><a href="https://docs.monbooru.com/">Documentation</a><a href="mailto:monbooru@proton.me">monbooru@proton.me</a></footer>
</main>
</body>
</html>
`))

var messageTmpl = template.Must(template.New("message").Parse(head + `<title>monbooru demo</title>
</head>
<body>
<main>
<h1>mon<span>booru</span> demo</h1>
<p class="note">{{.Text}}</p>
<footer><a href="{{.Back}}">Back to the demo</a></footer>
</main>
</body>
</html>
`))

var formAction = "'none'"

//go:embed favicon.png
var favicon []byte

func serveFavicon(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write(favicon)
}

func page(w http.ResponseWriter, code int, t *template.Template, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; form-action "+formAction+"; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(code)
	if err := t.Execute(w, data); err != nil {
		log.Printf("page: %v", err)
	}
}

func message(w http.ResponseWriter, code int, text, back string) {
	page(w, code, messageTmpl, map[string]string{"Text": text, "Back": back})
}
