// Package handler is the Vercel function of the hosted errand demo; see
// package hosted.
package handler

import (
	"net/http"

	"github.com/zzunkie/errand/hosted"
)

// Handler serves every request the rewrites in vercel.json send here.
func Handler(w http.ResponseWriter, r *http.Request) { hosted.Handler(w, r) }
