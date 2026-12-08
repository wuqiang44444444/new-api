package service

import "net/http"

// dropUpstreamBodyValidators removes metadata for the upstream representation
// once the gateway has modified the response body.
func dropUpstreamBodyValidators(headers http.Header) {
	for _, name := range [...]string{"Content-Digest", "Repr-Digest", "Digest", "Content-MD5", "ETag"} {
		headers.Del(name)
	}
}
