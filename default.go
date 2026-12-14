package httpproxy

import (
	"errors"
	"net/url"
	"sync"
)

// NewProxy returns a new instance of [Proxy] with the given
// proxy targets. Targets are selected in round-robin order.
// At least one target must be given. Otherwise, an error is returned.
func NewProxy(targets ...string) (*Proxy, error) {
	if len(targets) == 0 {
		return nil, errors.New("go-httpproxy/httpproxy: no proxy target is given")
	}
	ts := make([]*url.URL, 0, len(targets))
	for _, t := range targets {
		u, err := url.Parse(t)
		if err != nil {
			return nil, err
		}
		ts = append(ts, u)
	}
	var mu sync.Mutex
	var index int
	return &Proxy{
		PreRoundTrip: func(pr *ProxyRequest) error {
			mu.Lock()
			defer mu.Unlock()
			if index >= len(ts) {
				index = 0
			}
			target := ts[index]
			index++
			RewriteURL(pr.Out.URL, target)
			SetViaHeader(pr.In, pr.Out.Header, "", "")
			SetForwardedHeader(pr.In, pr.Out.Header)
			SetXForwardedHeaders(pr.In, pr.Out.Header)
			return nil
		},
	}, nil
}

// RewriteURL rewrites the target URL using the template URL tpl.
// The scheme, user info, host and fragment are replaced with those of tpl,
// and the path and query are joined with those of tpl.
// The path is not normalized. For example, "/../secret" joined with "/api"
// becomes "/api/../secret". It does not guarantee that the resulting path
// stays under the path of tpl.
func RewriteURL(target, tpl *url.URL) {
	target.Scheme = tpl.Scheme
	target.User = tpl.User
	target.Host = tpl.Host
	target.Path, target.RawPath = joinPath(tpl, target)
	target.Fragment = tpl.Fragment
	target.RawFragment = tpl.RawFragment
	target.RawQuery = joinWithByte(tpl.RawQuery, target.RawQuery, '&')
	target.ForceQuery = tpl.ForceQuery
	target.OmitHost = tpl.OmitHost
}

// joinPath joins the paths of left and right.
// It returns the joined path and raw path that can be set to
// [url.URL.Path] and [url.URL.RawPath].
// The paths are joined in escaped form so that escaped characters
// such as "%2F" are preserved.
func joinPath(left, right *url.URL) (path, rawPath string) {
	escaped := joinWithByte(left.EscapedPath(), right.EscapedPath(), '/')
	path, err := url.PathUnescape(escaped)
	if err != nil {
		// Never happen because EscapedPath always returns valid escaped paths.
		return joinWithByte(left.Path, right.Path, '/'), ""
	}
	// Set RawPath only when it differs from the default encoding of path,
	// in the same way as [url.URL] does.
	if escaped != (&url.URL{Path: path}).EscapedPath() {
		rawPath = escaped
	}
	return path, rawPath
}

func joinWithByte(left, right string, b byte) string {
	if left == "" {
		return right
	}
	if right == "" {
		return left
	}
	leftHasByte := left[len(left)-1] == b
	rightHasByte := right[0] == b
	if leftHasByte && rightHasByte {
		return left + right[1:]
	}
	if !leftHasByte && !rightHasByte {
		return left + string(b) + right
	}
	return left + right
}
