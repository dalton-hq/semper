package endpoint

import "net/http"

// TransportOf is the transport under a client's endpoint check, for tests
// that look at its proxy and TLS settings.
func TransportOf(c *http.Client) *http.Transport {
	ch, ok := c.Transport.(checked)
	if !ok {
		return nil
	}
	return ch.next
}
