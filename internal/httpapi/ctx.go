package httpapi

import (
	"context"
	"net/http"
)

func ctxOf(r *http.Request) context.Context { return r.Context() }
