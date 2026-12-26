package web

import "embed"

//go:embed index.html style.css app.js onu.js onu.css
var Assets embed.FS
