package probe

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/netip"
)

const (
	maxIPPReply  = 16 << 10
	ippMediaType = "application/ipp"
	ippPath      = "/ipp/print"
)

// RFC 8010 §§3-4, RFC 8011 §4.2.5. The operation, path and attribute
// allowlist are fixed. Plugins cannot supply a URL, headers or a print job.
func printerAttributes(endpoint netip.AddrPort) []byte {
	// IPP/1.1, Get-Printer-Attributes, request ID 1, operation attributes.
	data := []byte{1, 1, 0, 0x0b, 0, 0, 0, 1, 1}
	field := func(s string) {
		data = binary.BigEndian.AppendUint16(data, uint16(len(s))) //nolint:gosec // literals and IPv4 only
		data = append(data, s...)
	}
	attribute := func(tag byte, name, value string) {
		data = append(data, tag)
		field(name)
		field(value)
	}
	const (
		charset  = 0x47
		language = 0x48
		uri      = 0x45
		keyword  = 0x44
		end      = 0x03
	)
	attribute(charset, "attributes-charset", "utf-8")
	attribute(language, "attributes-natural-language", "en")
	attribute(uri, "printer-uri", "ipp://"+endpoint.String()+ippPath)
	attribute(keyword, "requested-attributes", "printer-make-and-model")
	attribute(keyword, "", "printer-firmware-string-version")
	return append(data, end)
}

func exchangeIPP(ctx context.Context, endpoint netip.AddrPort) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok || endpoint.Port() == 0 || !unicastIPv4(endpoint.Addr(), nil) {
		return nil, errors.New("invalid IPP exchange")
	}
	body := bytes.NewReader(printerAttributes(endpoint))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+endpoint.String()+ippPath, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", ippMediaType)
	// One direct round trip. No environment proxy, redirects, cookies,
	// compression or reused connection that could cause a retry.
	transport := http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: maxIPPReply}
	res, err := transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	media, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || media != ippMediaType || res.StatusCode != http.StatusOK {
		return nil, errors.New("unexpected IPP response")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxIPPReply+1))
	if err != nil || len(data) == 0 || len(data) > maxIPPReply {
		return nil, errors.New("invalid IPP body")
	}
	return data, nil
}
