//go:build !windows

package tvbox

import "net/http"

// Android resolves the control inside the isolated Spider process.
func engineControlHTTP(int) *http.Client { return nil }
