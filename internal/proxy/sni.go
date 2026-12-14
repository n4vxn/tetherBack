package proxy

import "bufio"

// clientHelloServerName peeks at a TLS ClientHello without consuming it and
// returns the SNI hostname. It is used for SOCKS streams whose target is a
// bare IP address: the hostname is required both for the intercepted
// certificate and for the upstream TLS handshake.
func clientHelloServerName(br *bufio.Reader) string {
	head, err := br.Peek(5)
	if err != nil || head[0] != 0x16 {
		return ""
	}
	recordLen := int(head[3])<<8 | int(head[4])
	if recordLen <= 0 || recordLen > 1<<14 {
		return ""
	}
	record, err := br.Peek(5 + recordLen)
	if err != nil {
		return ""
	}
	return parseClientHelloSNI(record[5 : 5+recordLen])
}

func parseClientHelloSNI(rec []byte) string {
	if len(rec) < 4 || rec[0] != 1 { // handshake type: client_hello
		return ""
	}
	bodyLen := int(rec[1])<<16 | int(rec[2])<<8 | int(rec[3])
	if bodyLen < 34 || 4+bodyLen > len(rec) {
		return ""
	}
	b := rec[4 : 4+bodyLen]
	p := 34 // version + random
	if p >= len(b) {
		return ""
	}
	sessionLen := int(b[p])
	p += 1 + sessionLen
	if p+2 > len(b) {
		return ""
	}
	cipherLen := int(b[p])<<8 | int(b[p+1])
	p += 2 + cipherLen
	if p >= len(b) {
		return ""
	}
	compLen := int(b[p])
	p += 1 + compLen
	if p+2 > len(b) {
		return ""
	}
	extLen := int(b[p])<<8 | int(b[p+1])
	p += 2
	end := p + extLen
	if end > len(b) {
		end = len(b)
	}
	for p+4 <= end {
		typ := int(b[p])<<8 | int(b[p+1])
		l := int(b[p+2])<<8 | int(b[p+3])
		p += 4
		if p+l > end {
			return ""
		}
		if typ == 0 { // server_name
			d := b[p : p+l]
			if len(d) < 2 {
				return ""
			}
			q := 2 // server_name_list length
			for q+3 <= len(d) {
				nameType := d[q]
				nameLen := int(d[q+1])<<8 | int(d[q+2])
				q += 3
				if q+nameLen > len(d) {
					return ""
				}
				if nameType == 0 {
					return string(d[q : q+nameLen])
				}
				q += nameLen
			}
			return ""
		}
		p += l
	}
	return ""
}
