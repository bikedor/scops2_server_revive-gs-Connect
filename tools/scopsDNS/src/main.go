// SCOPS window for macOS and Linux. One program, no Python.
// Same jobs as the Windows window: DNS check, find the console, local DNS, UPnP.
package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	mrand "math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	version  = "V8.23"
	serverIP = "38.49.212.120"
	lobbyTCP = 40000
	relayUDP = 45000
	mapDesc  = "SCCT-PS2"
	leaseSec = 3600
	canaryIP = "192.0.2.1"
	ttl      = 60
)

var (
	gameSuffixes = []string{"ubisoft.com", "ubi.com", "gamespy.com", "gamespy.net", "dnas.playstation.org"}
	upstreams    = []string{"1.1.1.1", "8.8.8.8", "9.9.9.9"}
	ssdpSTs      = []string{
		"urn:schemas-upnp-org:device:InternetGatewayDevice:1",
		"urn:schemas-upnp-org:device:InternetGatewayDevice:2",
		"urn:schemas-upnp-org:service:WANIPConnection:1",
		"urn:schemas-upnp-org:service:WANPPPConnection:1",
	}
	ps2Era  = map[string]bool{"00041f": true, "001315": true, "0015c1": true}
	sonyOUI = map[string]bool{
		"00041f": true, "001315": true, "0015c1": true, "0019c5": true, "001d0d": true, "001fa7": true,
		"00248d": true, "00d9d1": true, "00e421": true, "04f778": true, "0c7043": true, "0cfe45": true,
		"280dfc": true, "2840dd": true, "2c9e00": true, "2ccc44": true, "50b03b": true, "54e6fd": true,
		"5c843c": true, "5c9666": true, "68286c": true, "70662a": true, "709e29": true, "78c881": true,
		"78e04d": true, "84e657": true, "904748": true, "98fa2e": true, "9c37cb": true, "a8e3ee": true,
		"b40ad8": true, "b41f4d": true, "bc3329": true, "bc60a7": true, "c0151b": true, "c84aa0": true,
		"c863f1": true, "d4f7d5": true, "e86e3a": true, "ec748c": true, "f46412": true, "f8461c": true,
		"f8d0ac": true, "fc0fe6": true, "fcca40": true, "0022a6": true,
	}
	reIP  = regexp.MustCompile(`\b(\d{1,3}(?:\.\d{1,3}){3})\b`)
	reMAC = regexp.MustCompile(`\b([0-9a-fA-F]{1,2}(?:[:\-][0-9a-fA-F]{1,2}){5})\b`)
	reLoc = regexp.MustCompile(`(?im)^location:\s*(\S+)`)
	reTag = regexp.MustCompile(`(?i)<(?:\w+:)?([A-Za-z0-9]+)>\s*([^<]*)`)
)

func gamePorts() []int {
	p := []int{3658}
	for i := 10070; i <= 10080; i++ {
		p = append(p, i)
	}
	return p
}

func myIP() string {
	for _, t := range []string{"8.8.8.8", "10.255.255.255"} {
		c, err := net.Dial("udp", t+":1")
		if err != nil {
			continue
		}
		ip := c.LocalAddr().(*net.UDPAddr).IP.String()
		c.Close()
		if ip != "" && !strings.HasPrefix(ip, "127.") && !strings.HasPrefix(ip, "0.") {
			return ip
		}
	}
	return "127.0.0.1"
}

func formatIP(ip string) string {
	parts := strings.Split(ip, ".")
	if len(parts) != 4 {
		return ip
	}
	out := make([]string, 4)
	for i, p := range parts {
		n, _ := strconv.Atoi(p)
		out[i] = fmt.Sprintf("%03d", n)
	}
	return strings.Join(out, ".")
}

func ipPrivate(ip string) bool {
	a := net.ParseIP(ip)
	if a == nil || a.To4() == nil {
		return true
	}
	ip4 := a.To4()
	if ip4[0] == 10 || ip4[0] == 127 || (ip4[0] == 192 && ip4[1] == 168) || (ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31) {
		return true
	}
	if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
		return true
	}
	if ip4[0] == 169 && ip4[1] == 254 {
		return true
	}
	if ip == "0.0.0.0" || ip == "255.255.255.255" {
		return true
	}
	return false
}

// --- DNS packets ---

func dnsQuery(name string, qtype, qclass uint16) []byte {
	var b bytes.Buffer
	tid := uint16(mrand.Intn(65536))
	binary.Write(&b, binary.BigEndian, tid)
	binary.Write(&b, binary.BigEndian, uint16(0x0100))
	binary.Write(&b, binary.BigEndian, uint16(1))
	binary.Write(&b, binary.BigEndian, uint16(0))
	binary.Write(&b, binary.BigEndian, uint16(0))
	binary.Write(&b, binary.BigEndian, uint16(0))
	for _, part := range strings.Split(name, ".") {
		b.WriteByte(byte(len(part)))
		b.WriteString(part)
	}
	b.WriteByte(0)
	binary.Write(&b, binary.BigEndian, qtype)
	binary.Write(&b, binary.BigEndian, qclass)
	return b.Bytes()
}

func parseQuestion(data []byte) (name string, qtype int, end int, ok bool) {
	if len(data) < 12 {
		return
	}
	flags := binary.BigEndian.Uint16(data[2:])
	qd := binary.BigEndian.Uint16(data[4:])
	if flags&0x8000 != 0 || qd != 1 {
		return
	}
	var labels []string
	off := 12
	for {
		if off >= len(data) {
			return
		}
		n := int(data[off])
		off++
		if n == 0 {
			break
		}
		if n&0xC0 != 0 || off+n > len(data) {
			return
		}
		labels = append(labels, string(data[off:off+n]))
		off += n
	}
	if off+4 > len(data) {
		return
	}
	qtype = int(binary.BigEndian.Uint16(data[off:]))
	return strings.ToLower(strings.Join(labels, ".")), qtype, off + 4, true
}

func isGameName(name string) bool {
	name = strings.TrimSuffix(name, ".")
	if name == "noname" {
		return true
	}
	for _, s := range gameSuffixes {
		if name == s || strings.HasSuffix(name, "."+s) {
			return true
		}
	}
	return false
}

func gameAnswer(query []byte, qEnd, qtype int, ip string) []byte {
	rd := binary.BigEndian.Uint16(query[2:]) & 0x0100
	flags := uint16(0x8000|0x0400|0x0080) | rd
	var ans []byte
	anc := uint16(0)
	if qtype == 1 || qtype == 255 {
		ip4 := net.ParseIP(ip).To4()
		ans = make([]byte, 16)
		binary.BigEndian.PutUint16(ans[0:], 0xC00C)
		binary.BigEndian.PutUint16(ans[2:], 1)
		binary.BigEndian.PutUint16(ans[4:], 1)
		binary.BigEndian.PutUint32(ans[6:], ttl)
		binary.BigEndian.PutUint16(ans[10:], 4)
		copy(ans[12:], ip4)
		anc = 1
	}
	hdr := make([]byte, 12)
	copy(hdr[:2], query[:2])
	binary.BigEndian.PutUint16(hdr[2:], flags)
	binary.BigEndian.PutUint16(hdr[4:], 1)
	binary.BigEndian.PutUint16(hdr[6:], anc)
	return append(append(hdr, query[12:qEnd]...), ans...)
}

func servfail(query []byte) []byte {
	name, _, end, ok := parseQuestion(query)
	_ = name
	qsec := []byte{}
	qd := uint16(0)
	if ok {
		qsec = query[12:end]
		qd = 1
	}
	rd := uint16(0)
	if len(query) >= 4 {
		rd = binary.BigEndian.Uint16(query[2:]) & 0x0100
	}
	hdr := make([]byte, 12)
	if len(query) >= 2 {
		copy(hdr[:2], query[:2])
	}
	binary.BigEndian.PutUint16(hdr[2:], 0x8000|rd|0x0080|2)
	binary.BigEndian.PutUint16(hdr[4:], qd)
	return append(hdr, qsec...)
}

type probeResult struct {
	ok      bool
	src     string
	rcode   int
	answers []string
	txt     []string
	local   bool
}

func skipName(resp []byte, off int) int {
	for off < len(resp) {
		if resp[off]&0xC0 != 0 {
			return off + 2
		}
		n := int(resp[off])
		off++
		if n == 0 {
			return off
		}
		off += n
	}
	return off
}

func aRecords(resp []byte) []string {
	if len(resp) < 12 {
		return nil
	}
	off := 12
	qd := int(binary.BigEndian.Uint16(resp[4:]))
	an := int(binary.BigEndian.Uint16(resp[6:]))
	for i := 0; i < qd; i++ {
		off = skipName(resp, off)
		off += 4
		if off > len(resp) {
			return nil
		}
	}
	var found []string
	for i := 0; i < an; i++ {
		off = skipName(resp, off)
		if off+10 > len(resp) {
			return found
		}
		rtype := binary.BigEndian.Uint16(resp[off:])
		rdlen := int(binary.BigEndian.Uint16(resp[off+8:]))
		off += 10
		if off+rdlen > len(resp) {
			return found
		}
		if rtype == 1 && rdlen == 4 {
			found = append(found, net.IP(resp[off:off+4]).String())
		}
		off += rdlen
	}
	return found
}

func txtRecords(resp []byte) []string {
	if len(resp) < 12 {
		return nil
	}
	off := 12
	qd := int(binary.BigEndian.Uint16(resp[4:]))
	an := int(binary.BigEndian.Uint16(resp[6:]))
	for i := 0; i < qd; i++ {
		off = skipName(resp, off)
		off += 4
	}
	var found []string
	for i := 0; i < an; i++ {
		off = skipName(resp, off)
		if off+10 > len(resp) {
			return found
		}
		rtype := binary.BigEndian.Uint16(resp[off:])
		rdlen := int(binary.BigEndian.Uint16(resp[off+8:]))
		off += 10
		if off+rdlen > len(resp) {
			return found
		}
		if rtype == 16 && rdlen > 0 {
			ln := int(resp[off])
			if ln > 0 && off+1+ln <= len(resp) {
				found = append(found, string(resp[off+1:off+1+ln]))
			}
		}
		off += rdlen
	}
	return found
}

// probePort is 53; tests point it elsewhere.
var probePort = 53

func probe(server, name string, qtype, qclass uint16, timeout time.Duration) probeResult {
	q := dnsQuery(name, qtype, qclass)
	dst := &net.UDPAddr{IP: net.ParseIP(server), Port: probePort}
	if dst.IP == nil {
		return probeResult{rcode: -1}
	}
	// V8.23: an unconnected socket, like scopsDNS.py (sendto/recvfrom). A connected socket only accepts replies
	// from the address it asked, so an answer from the router or another DNS server was dropped by the system and
	// showed as "no reply". Unconnected, the first reply is read whoever sent it, and src is the real sender.
	c, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return probeResult{rcode: -1}
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(timeout))
	if _, err = c.WriteToUDP(q, dst); err != nil {
		return probeResult{rcode: -1}
	}
	buf := make([]byte, 4096)
	n, from, err := c.ReadFromUDP(buf)
	if err != nil {
		return probeResult{rcode: -1}
	}
	src := ""
	if from != nil && from.IP != nil {
		src = from.IP.String()
	}
	if n < 12 || !bytes.Equal(buf[:2], q[:2]) {
		return probeResult{src: src, rcode: -1}
	}
	resp := buf[:n]
	flags := binary.BigEndian.Uint16(resp[2:])
	local := ipPrivate(src) || strings.HasPrefix(src, "127.")
	return probeResult{ok: true, src: src, rcode: int(flags & 0xF), answers: aRecords(resp), txt: txtRecords(resp), local: local}
}

func srcKind(src, server string, own map[string]bool) string {
	if src == "" {
		return ""
	}
	if strings.HasPrefix(src, "127.") || own[src] {
		return "pc"
	}
	if src == server {
		return "server"
	}
	if ipPrivate(src) {
		return "router"
	}
	return "remote"
}

func ownIPs() map[string]bool {
	m := map[string]bool{myIP(): true}
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ip, _, err := net.ParseCIDR(a.String())
			if err != nil || ip.To4() == nil {
				continue
			}
			s := ip.String()
			if !strings.HasPrefix(s, "127.") && !strings.HasPrefix(s, "169.254.") {
				m[s] = true
			}
		}
	}
	return m
}

type wrongAns struct {
	text, src, kind string
}

func detectHijack() (ok bool, lines []string) {
	own := ownIPs()
	names := []string{"gsconnect.ubisoft.com", "gate1.us.dnas.playstation.org", "gsconnect.ubisoft.com"}
	var wrong []wrongAns
	for _, name := range names {
		r := probe(serverIP, name, 1, 1, 2500*time.Millisecond)
		if r.ok && contains(r.answers, serverIP) && r.src == serverIP {
			return true, []string{
				fmt.Sprintf("SCOPS DNS %s answered %s with %s.", serverIP, name, serverIP),
				"no hijack detected: your ISP lets you use the SCOPS DNS directly.",
			}
		}
		if r.ok && !(r.rcode == 5 && r.src == serverIP) {
			got := strings.Join(r.answers, ", ")
			if got == "" {
				got = fmt.Sprintf("no address (code %d)", r.rcode)
			}
			where := r.src
			if r.local {
				where = "this PC or your home network"
			}
			wrong = append(wrong, wrongAns{text: fmt.Sprintf("%s came back as %s from %s", name, got, where), src: r.src})
		}
		time.Sleep(300 * time.Millisecond)
	}
	canary := probe(canaryIP, "gsconnect.ubisoft.com", 1, 1, 1500*time.Millisecond)
	fakeName := fmt.Sprintf("scops-check-%04x.invalid", mrand.Intn(0xffff))
	fake := probe(serverIP, fakeName, 1, 1, 1500*time.Millisecond)
	who := ""
	interesting := canary.ok || len(wrong) > 0 || (fake.ok && fake.rcode != 5)
	if interesting {
		for _, n := range []string{"version.bind", "id.server"} {
			r := probe(serverIP, n, 16, 3, 1500*time.Millisecond)
			if r.ok && len(r.txt) > 0 {
				who = r.txt[0]
				if len(who) > 60 {
					who = who[:60]
				}
				break
			}
		}
	}
	by := ""
	if who != "" {
		by = fmt.Sprintf(" (it calls itself '%s')", who)
	}
	for i := range wrong {
		wrong[i].kind = srcKind(wrong[i].src, serverIP, own)
	}
	fakeKind := ""
	if fake.ok && fake.rcode != 5 {
		fakeKind = srcKind(fake.src, serverIP, own)
	}
	var remote, router, pc, forged []wrongAns
	for _, w := range wrong {
		switch w.kind {
		case "remote":
			remote = append(remote, w)
		case "router":
			router = append(router, w)
		case "pc":
			pc = append(pc, w)
		case "server":
			forged = append(forged, w)
		}
	}
	if len(remote) > 0 || len(router) > 0 || fakeKind == "remote" || fakeKind == "router" {
		var reason, detail string
		if len(router) > 0 || fakeKind == "router" {
			src := fake.src
			if len(router) > 0 {
				src = router[0].src
			}
			reason = fmt.Sprintf("your router (%s) answers DNS itself%s", src, by)
		} else {
			src := fake.src
			if len(remote) > 0 {
				src = remote[0].src
			}
			reason = fmt.Sprintf("questions sent to %s are answered by another DNS server (%s)%s", serverIP, src, by)
		}
		if len(wrong) > 0 {
			var ts []string
			for _, w := range wrong {
				ts = append(ts, w.text)
			}
			detail = strings.Join(ts, "; ")
		} else {
			detail = "a test name came back from " + fake.src
		}
		return false, []string{
			fmt.Sprintf("ISP DNS hijack detected: %s, not %s.", reason, serverIP),
			"detail: " + detail,
			"A PS2 set straight to the SCOPS DNS will not work from this network. Use the local DNS.",
		}
	}
	if canary.ok || len(pc) > 0 || len(forged) > 0 || fakeKind == "pc" || fakeKind == "server" {
		where := ""
		switch {
		case len(pc) > 0:
			where = pc[0].text
		case len(forged) > 0:
			where = strings.Replace(forged[0].text, "from "+serverIP, "in the name of "+serverIP, 1)
		case canary.ok:
			where = "a question sent to 192.0.2.1, where no DNS server exists, was answered"
		default:
			where = fmt.Sprintf("a test name came back with code %d", fake.rcode)
		}
		extra := ""
		if fake.ok && fake.rcode == 5 && fake.src == serverIP {
			extra = " The SCOPS server itself refused a test name, so it is reachable."
		}
		return false, []string{
			fmt.Sprintf("PC DNS filter: DNS on this PC or your network is answered by something else (%s)%s.%s", where, by, extra),
			fmt.Sprintf("Put %s in the PS2 first. If the game does not get online (DNAS error), use the local DNS.", serverIP),
		}
	}
	if fake.ok && fake.rcode == 5 && fake.src == serverIP {
		return false, []string{fmt.Sprintf("Could not get a SCOPS answer from %s, but the server itself is reachable. Try again in a minute.", serverIP)}
	}
	return false, []string{
		fmt.Sprintf("Could not get a SCOPS answer from %s (no reply).", serverIP),
		"Use the local DNS. The SCOPS DNS may be blocked on this network even if public DNS works.",
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func forwardQuery(query []byte) []byte {
	for _, up := range upstreams {
		c, err := net.DialTimeout("udp", up+":53", 2500*time.Millisecond)
		if err != nil {
			continue
		}
		_ = c.SetDeadline(time.Now().Add(2500 * time.Millisecond))
		_, _ = c.Write(query)
		buf := make([]byte, 4096)
		n, err := c.Read(buf)
		c.Close()
		if err == nil && n >= 2 && bytes.Equal(buf[:2], query[:2]) {
			return buf[:n]
		}
	}
	return nil
}

// --- find ---

func normMAC(m string) string {
	parts := regexp.MustCompile(`[:\-]`).Split(strings.ToLower(strings.TrimSpace(m)), -1)
	if len(parts) != 6 {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		if len(p) < 1 || len(p) > 2 {
			return ""
		}
		for _, c := range p {
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				return ""
			}
		}
		if len(p) == 1 {
			b.WriteByte('0')
		}
		b.WriteString(p)
	}
	if b.Len() != 12 {
		return ""
	}
	return b.String()
}

func fmtMAC(m string) string {
	var p []string
	for i := 0; i < 12; i += 2 {
		p = append(p, m[i:i+2])
	}
	return strings.Join(p, ":")
}

func neighbourTable() map[string]string {
	var out string
	var cmds [][]string
	switch runtime.GOOS {
	case "darwin":
		cmds = [][]string{{"arp", "-an"}}
	case "linux":
		cmds = [][]string{{"ip", "-4", "neigh"}, {"arp", "-an"}}
	default:
		cmds = [][]string{{"arp", "-a"}}
	}
	for _, c := range cmds {
		cmd := exec.Command(c[0], c[1:]...)
		b, err := cmd.Output()
		if err == nil && strings.TrimSpace(string(b)) != "" {
			out = string(b)
			break
		}
	}
	if out == "" && runtime.GOOS == "linux" {
		if b, err := os.ReadFile("/proc/net/arp"); err == nil {
			out = string(b)
		}
	}
	table := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		ipm := reIP.FindStringSubmatch(line)
		macm := reMAC.FindStringSubmatch(line)
		if ipm == nil || macm == nil {
			continue
		}
		mac := normMAC(macm[1])
		if mac != "" && mac != "000000000000" && mac != "ffffffffffff" {
			table[ipm[1]] = mac
		}
	}
	return table
}

type foundDev struct {
	era int
	ip  string
	mac string
}

func findConsoles(my string) []foundDev {
	ip := net.ParseIP(my).To4()
	if ip == nil {
		return nil
	}
	base := fmt.Sprintf("%d.%d.%d.", ip[0], ip[1], ip[2])
	s, err := net.ListenPacket("udp4", my+":0")
	if err != nil {
		s, err = net.ListenPacket("udp4", ":0")
		if err != nil {
			return nil
		}
	}
	defer s.Close()
	for i := 1; i < 255; i++ {
		h := fmt.Sprintf("%s%d", base, i)
		if h == my {
			continue
		}
		dst, err := net.ResolveUDPAddr("udp4", h+":9")
		if err != nil {
			continue
		}
		_, _ = s.WriteTo([]byte("scops"), dst)
	}
	time.Sleep(2500 * time.Millisecond)
	var found []foundDev
	_, ipnet, err := net.ParseCIDR(fmt.Sprintf("%s0/24", base))
	if err != nil {
		return nil
	}
	for ip, mac := range neighbourTable() {
		a := net.ParseIP(ip)
		if a == nil || !ipnet.Contains(a) || ip == my {
			continue
		}
		oui := ""
		if len(mac) >= 6 {
			oui = mac[:6]
		}
		if !sonyOUI[oui] {
			continue
		}
		era := 1
		if ps2Era[oui] {
			era = 0
		}
		found = append(found, foundDev{era, ip, mac})
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].era != found[j].era {
			return found[i].era < found[j].era
		}
		return found[i].ip < found[j].ip
	})
	return found
}

func reportFind(my string) (bool, string) {
	var b strings.Builder
	parts := strings.Split(my, ".")
	prefix := my
	if len(parts) == 4 {
		prefix = strings.Join(parts[:3], ".")
	}
	fmt.Fprintf(&b, "Looking for a PS2 on %s.x (takes a few seconds). The PS2 must be at the game's online menu so its network is on.\n", prefix)
	found := findConsoles(my)
	if len(found) == 0 {
		b.WriteString("PS2 NOT FOUND: no Sony network device answered. Start the game's online menu on the PS2 (past the network connection screen), check it is on the same network as this computer (not a guest Wi-Fi), then try again.\n")
		return false, b.String()
	}
	for _, d := range found {
		kind := "other Sony device (PS3/PS4/PS5?)"
		label := "SONY DEVICE"
		if d.era == 0 {
			kind = "PS2-era Sony network adapter (or PCSX2)"
			label = "PS2 FOUND"
		}
		fmt.Fprintf(&b, "%s: %s (MAC %s, %s)\n", label, d.ip, fmtMAC(d.mac), kind)
	}
	return true, b.String()
}

// --- UPnP ---

type wanSvc struct {
	typ  string
	ctl  string
	name string
}

func httpNoProxy(method, raw string, body []byte, soap string) (int, string) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, raw, rdr)
	if err != nil {
		return -1, err.Error()
	}
	req.Header.Set("User-Agent", "scopsDNS")
	if body != nil {
		req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
		req.Header.Set("SOAPAction", `"`+soap+`"`)
	}
	cli := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
	resp, err := cli.Do(req)
	if err != nil {
		return -1, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, string(b)
}

func soapField(text, name string) string {
	for _, m := range reTag.FindAllStringSubmatch(text, -1) {
		if strings.EqualFold(m[1], name) {
			return strings.TrimSpace(m[2])
		}
	}
	return ""
}

func findIGD(cands []string) map[string]string {
	found := map[string]string{}
	group := &net.UDPAddr{IP: net.ParseIP("239.255.255.250"), Port: 1900}
	for _, cand := range cands {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(cand), Port: 0})
		if err != nil {
			continue
		}
		_ = conn.SetReadDeadline(time.Now().Add(2500 * time.Millisecond))
		for _, st := range ssdpSTs {
			q := fmt.Sprintf("M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: %s\r\n\r\n", st)
			_, _ = conn.WriteToUDP([]byte(q), group)
		}
		buf := make([]byte, 4096)
		deadline := time.Now().Add(2500 * time.Millisecond)
		for time.Now().Before(deadline) {
			_ = conn.SetReadDeadline(deadline)
			n, _, err := conn.ReadFromUDP(buf)
			if err != nil {
				break
			}
			if m := reLoc.FindSubmatch(buf[:n]); m != nil {
				loc := string(m[1])
				if _, ok := found[loc]; !ok {
					found[loc] = cand
				}
			}
		}
		conn.Close()
		if len(found) > 0 {
			break
		}
	}
	return found
}

func localName(tag string) string {
	if i := strings.LastIndex(tag, "}"); i >= 0 {
		return tag[i+1:]
	}
	return tag
}

func wanService(location string) *wanSvc {
	code, text := httpNoProxy("GET", location, nil, "")
	if code != 200 || text == "" {
		return nil
	}
	base := location
	friendly := ""
	type svcBits struct{ stype, ctl string }
	var services []svcBits
	dec := xml.NewDecoder(strings.NewReader(text))
	var cur *svcBits
	inService := false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := localName(t.Name.Local)
			if n == "service" {
				inService = true
				cur = &svcBits{}
			}
			if n == "URLBase" || n == "friendlyName" || n == "serviceType" || n == "controlURL" {
				var inner string
				_ = dec.DecodeElement(&inner, &t)
				inner = strings.TrimSpace(inner)
				switch n {
				case "URLBase":
					if inner != "" {
						base = inner
					}
				case "friendlyName":
					if friendly == "" {
						friendly = inner
					}
				case "serviceType":
					if cur != nil {
						cur.stype = inner
					}
				case "controlURL":
					if cur != nil {
						cur.ctl = inner
					}
				}
			}
		case xml.EndElement:
			if localName(t.Name.Local) == "service" && inService && cur != nil {
				services = append(services, *cur)
				inService = false
				cur = nil
			}
		}
	}
	baseU, err := url.Parse(base)
	if err != nil {
		return nil
	}
	var best *wanSvc
	for _, s := range services {
		if s.stype == "" || s.ctl == "" {
			continue
		}
		if !strings.Contains(s.stype, "WANIPConnection") && !strings.Contains(s.stype, "WANPPPConnection") {
			continue
		}
		ref, err := url.Parse(s.ctl)
		if err != nil {
			continue
		}
		svc := &wanSvc{typ: s.stype, ctl: baseU.ResolveReference(ref).String(), name: friendly}
		if strings.Contains(s.stype, "WANIPConnection") {
			return svc
		}
		if best == nil {
			best = svc
		}
	}
	return best
}

type igdResult struct {
	ok   bool
	code int
	text string
	desc string
}

func igdCall(svc *wanSvc, action, argXML string) igdResult {
	body := `<?xml version="1.0"?>` +
		`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">` +
		`<s:Body><u:` + action + ` xmlns:u="` + svc.typ + `">` + argXML + `</u:` + action + `></s:Body></s:Envelope>`
	code, text := httpNoProxy("POST", svc.ctl, []byte(body), svc.typ+"#"+action)
	if code == 200 {
		return igdResult{ok: true, text: text}
	}
	errn := code
	if m := regexp.MustCompile(`<(?:\w+:)?errorCode>\s*(\d+)`).FindStringSubmatch(text); m != nil {
		errn, _ = strconv.Atoi(m[1])
	}
	desc := soapField(text, "errorDescription")
	if errn == -1 {
		desc = text
	}
	return igdResult{code: errn, text: text, desc: desc}
}

func explain(code int, desc string) string {
	switch code {
	case -1:
		return "no answer from the router (" + desc + ")"
	case 401:
		return "the router does not offer port forwarding through UPnP (401)"
	case 501:
		return "the router refused the request (501 Action Failed)"
	case 606:
		return "the router does not allow UPnP changes (606). UPnP may be set to read-only."
	case 718:
		return "UDP port already forwarded to another device: " + desc
	default:
		return strings.TrimSpace(fmt.Sprintf("router error %d %s", code, desc))
	}
}

func getMapping(svc *wanSvc, port int) (client, desc string, ok bool) {
	r := igdCall(svc, "GetSpecificPortMappingEntry",
		fmt.Sprintf("<NewRemoteHost></NewRemoteHost><NewExternalPort>%d</NewExternalPort><NewProtocol>UDP</NewProtocol>", port))
	if !r.ok {
		return "", "", false
	}
	return soapField(r.text, "NewInternalClient"), soapField(r.text, "NewPortMappingDescription"), true
}

func removeMapping(svc *wanSvc, port int) {
	igdCall(svc, "DeletePortMapping",
		fmt.Sprintf("<NewRemoteHost></NewRemoteHost><NewExternalPort>%d</NewExternalPort><NewProtocol>UDP</NewProtocol>", port))
}

func addMapping(svc *wanSvc, port int, client string) (bool, string) {
	lease := leaseSec
	var r igdResult
	for try := 0; try < 3; try++ {
		arg := fmt.Sprintf("<NewRemoteHost></NewRemoteHost><NewExternalPort>%d</NewExternalPort><NewProtocol>UDP</NewProtocol><NewInternalPort>%d</NewInternalPort><NewInternalClient>%s</NewInternalClient><NewEnabled>1</NewEnabled><NewPortMappingDescription>%s</NewPortMappingDescription><NewLeaseDuration>%d</NewLeaseDuration>",
			port, port, client, mapDesc, lease)
		r = igdCall(svc, "AddPortMapping", arg)
		if r.ok {
			got, _, ok := getMapping(svc, port)
			if ok && got == client {
				return true, ""
			}
			if ok && got != client {
				return false, fmt.Sprintf("UDP %d: router pointed it at %s, not %s. Turn off UPnP secure mode, or forward the ports by hand.", port, got, client)
			}
			return false, fmt.Sprintf("UDP %d: the router accepted the forward but would not read it back.", port)
		}
		if r.code == 725 && lease != 0 {
			lease = 0
			continue
		}
		if r.code == 718 {
			exClient, exDesc, ok := getMapping(svc, port)
			if ok && (exClient == client || strings.HasPrefix(exDesc, "SCCT")) {
				removeMapping(svc, port)
				continue
			}
			if ok {
				r.desc = fmt.Sprintf("already forwarded to %s (%s)", exClient, exDesc)
			}
		}
		return false, fmt.Sprintf("UDP %d: %s", port, explain(r.code, r.desc))
	}
	return false, fmt.Sprintf("UDP %d: %s", port, explain(r.code, r.desc))
}

func sendOpenFlag() bool {
	c, err := net.DialTimeout("udp", fmt.Sprintf("%s:%d", serverIP, relayUDP), 2*time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	_, err = c.Write([]byte(`{"op":"upnp_open"}`))
	return err == nil
}

// --- running service ---

type service struct {
	mu      sync.Mutex
	log     []string
	udp     *net.UDPConn
	tcp     net.Listener
	upnpEnd chan struct{} // closed to end the current UPnP session's refresh loop (V8.23: one session at a time)
	mapMu   sync.Mutex    // one Check UPnP at a time
	gen     int           // bumped by stop(); a Check UPnP that started before a Stop undoes its forwards
	mapped  []int
	svc     *wanSvc
	ps2     string
	public  bool
	running bool
	gameFW  bool
}

var (
	svc       service
	pageToken string
)

func (s *service) addLog(line string) {
	s.mu.Lock()
	s.log = append(s.log, line)
	if len(s.log) > 400 {
		s.log = s.log[len(s.log)-400:]
	}
	s.mu.Unlock()
}

func (s *service) lines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.log))
	copy(out, s.log)
	return out
}

func answerPacket(data []byte, client string) []byte {
	name, qtype, end, ok := parseQuestion(data)
	if !ok {
		return servfail(data)
	}
	if isGameName(name) {
		svc.addLog(fmt.Sprintf("Console at %s looked up %s -> %s (SCOPS)", client, name, serverIP))
		return gameAnswer(data, end, qtype, serverIP)
	}
	if resp := forwardQuery(data); resp != nil {
		return resp
	}
	return servfail(data)
}

func dnsPort() int {
	if p := os.Getenv("SCOPS_DNS_PORT"); p != "" {
		n, err := strconv.Atoi(p)
		if err == nil && n > 0 && n < 65536 {
			return n
		}
	}
	return 53
}

// --- firewall ---
//
// V8.23: SCOPS only removes firewall rules SCOPS added. Before, Stop and --close-firewall deleted "allow 53/udp",
// "allow 3658/udp" and so on by port number, so a rule the player had made themselves (a Pi-hole on 53, PCSX2 ports
// opened by hand) was deleted too. Now a rule that is already there is left alone and not recorded; a rule SCOPS adds is
// written to scops-firewall-added.txt next to the launchers, and only rules in that file are ever removed. iptables
// rules carry the comment scopsDNS / scopsDNS-game, so they were already safe and keep working as before.

type fwRule struct {
	tool string // "ufw" or "firewalld"
	spec string // ufw: 53/udp, 10070:10080/udp; firewalld: 53/udp, 10070-10080/udp
}

var fwMu sync.Mutex

func fwStatePath() string {
	if p := os.Getenv("SCOPS_FW_STATE"); p != "" {
		return p
	}
	exe, err := os.Executable()
	if err != nil {
		return "scops-firewall-added.txt"
	}
	// The programs live in bin/; the file goes next to the launchers.
	return filepath.Join(filepath.Dir(filepath.Dir(exe)), "scops-firewall-added.txt")
}

func fwLoad() []fwRule {
	b, err := os.ReadFile(fwStatePath())
	if err != nil {
		return nil
	}
	var out []fwRule
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && (f[0] == "ufw" || f[0] == "firewalld") {
			out = append(out, fwRule{f[0], f[1]})
		}
	}
	return out
}

func fwSave(rules []fwRule) {
	if len(rules) == 0 {
		_ = os.Remove(fwStatePath())
		return
	}
	var b strings.Builder
	b.WriteString("# Firewall rules SCOPS added. Only these are removed by Stop or --close-firewall.\n")
	for _, r := range rules {
		b.WriteString(r.tool + " " + r.spec + "\n")
	}
	_ = os.WriteFile(fwStatePath(), []byte(b.String()), 0o644)
}

func fwHas(r fwRule) bool {
	switch r.tool {
	case "ufw":
		out, err := exec.Command("ufw", "show", "added").Output()
		if err != nil {
			return false
		}
		want := "ufw allow " + r.spec
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			if line == want || strings.HasPrefix(line, want+" ") {
				return true
			}
		}
	case "firewalld":
		return exec.Command("firewall-cmd", "--permanent", "--query-port="+r.spec).Run() == nil
	}
	return false
}

func fwAdd(r fwRule, comment string) error {
	if r.tool == "ufw" {
		return exec.Command("ufw", "allow", r.spec, "comment", comment).Run()
	}
	return exec.Command("firewall-cmd", "--permanent", "--add-port="+r.spec).Run()
}

func fwDel(r fwRule) {
	if r.tool == "ufw" {
		_ = exec.Command("ufw", "delete", "allow", r.spec).Run()
		return
	}
	_ = exec.Command("firewall-cmd", "--permanent", "--remove-port="+r.spec).Run()
}

// fwOpen adds the rules that are not already there and records the ones it added.
// Returns how many it added, how many were already there, and how many failed.
func fwOpen(rules []fwRule, comment string) (added, kept, failed int) {
	fwMu.Lock()
	defer fwMu.Unlock()
	state := fwLoad()
	for _, r := range rules {
		recorded := false
		for _, s := range state {
			if s == r {
				recorded = true
			}
		}
		if fwHas(r) {
			if !recorded {
				kept++ // the player's own rule: leave it, never remove it
			}
			continue
		}
		if err := fwAdd(r, comment); err != nil {
			failed++
			continue
		}
		added++
		if !recorded {
			state = append(state, r)
		}
	}
	fwSave(state)
	if added > 0 && rules[0].tool == "firewalld" {
		_ = exec.Command("firewall-cmd", "--reload").Run()
	}
	return
}

// fwClose removes only the recorded rules that are in this set.
func fwClose(rules []fwRule) int {
	fwMu.Lock()
	defer fwMu.Unlock()
	state := fwLoad()
	var keep []fwRule
	n := 0
	reload := false
	for _, s := range state {
		mine := false
		for _, r := range rules {
			if s == r {
				mine = true
			}
		}
		if mine {
			fwDel(s)
			n++
			if s.tool == "firewalld" {
				reload = true
			}
		} else {
			keep = append(keep, s)
		}
	}
	fwSave(keep)
	if reload {
		_ = exec.Command("firewall-cmd", "--reload").Run()
	}
	return n
}

func linuxFwTool() string {
	if _, err := exec.LookPath("ufw"); err == nil {
		return "ufw"
	}
	if _, err := exec.LookPath("firewall-cmd"); err == nil {
		return "firewalld"
	}
	if _, err := exec.LookPath("iptables"); err == nil {
		return "iptables"
	}
	return ""
}

func dnsRules(tool string) []fwRule {
	return []fwRule{{tool, "53/udp"}, {tool, "53/tcp"}}
}

func gameRules(tool string) []fwRule {
	if tool == "ufw" {
		return []fwRule{{tool, "3658/udp"}, {tool, "10070:10080/udp"}}
	}
	return []fwRule{{tool, "3658/udp"}, {tool, "10070-10080/udp"}}
}

func fwSummary(what string, added, kept, failed int) string {
	switch {
	case failed > 0 && added == 0 && kept == 0:
		return fmt.Sprintf("could not add %s. Allow them yourself if a firewall is on.", what)
	case kept > 0 && added == 0:
		return fmt.Sprintf("%s were already allowed by your own rules (left as they are).", what)
	case kept > 0:
		return fmt.Sprintf("%s allowed (some were already allowed by your own rules; those are left as they are).", what)
	default:
		return fmt.Sprintf("%s allowed.", what)
	}
}

func iptablesRules(p, comment string, ports []string, protos []string, add bool) bool {
	ok := true
	for _, proto := range protos {
		for _, dport := range ports {
			args := []string{"INPUT", "-p", proto, "--dport", dport, "-m", "comment", "--comment", comment, "-j", "ACCEPT"}
			if add {
				if exec.Command(p, append([]string{"-C"}, args...)...).Run() != nil {
					if exec.Command(p, append([]string{"-I"}, args...)...).Run() != nil {
						ok = false
					}
				}
			} else {
				_ = exec.Command(p, append([]string{"-D"}, args...)...).Run()
			}
		}
	}
	return ok
}

func gamePortStrings() []string {
	var s []string
	for _, p := range gamePorts() {
		s = append(s, strconv.Itoa(p))
	}
	return s
}

func openDNSFirewall() string {
	if os.Geteuid() != 0 {
		return "Firewall left alone (this was not started with your password). If the PS2 cannot reach this computer, allow UDP and TCP port 53."
	}
	switch runtime.GOOS {
	case "darwin":
		fw := "/usr/libexec/ApplicationFirewall/socketfilterfw"
		exe, err := os.Executable()
		if err != nil {
			return "macOS firewall was not changed. Allow incoming connections if macOS asks."
		}
		_ = exec.Command(fw, "--add", exe).Run()
		if err := exec.Command(fw, "--unblockapp", exe).Run(); err != nil {
			return "macOS firewall was not changed. Allow incoming connections if macOS asks."
		}
		return "macOS firewall: this program is allowed through."
	case "linux":
		switch tool := linuxFwTool(); tool {
		case "ufw", "firewalld":
			a, k, f := fwOpen(dnsRules(tool), "scopsDNS")
			return fmt.Sprintf("Linux firewall (%s): %s", tool, fwSummary("UDP and TCP 53", a, k, f))
		case "iptables":
			p, _ := exec.LookPath("iptables")
			if !iptablesRules(p, "scopsDNS", []string{"53"}, []string{"udp", "tcp"}, true) {
				return "iptables did not add port 53. Allow UDP and TCP 53 yourself if the PS2 cannot reach this computer."
			}
			return "Linux firewall (iptables): UDP and TCP 53 allowed until reboot."
		}
	}
	return "No firewall tool found. If you use one, allow UDP and TCP port 53."
}

func closeDNSFirewall() string {
	if os.Geteuid() != 0 {
		return "Removing firewall rules needs your password. Run: sudo ./start_scopsDNS.sh --close-firewall"
	}
	switch runtime.GOOS {
	case "darwin":
		fw := "/usr/libexec/ApplicationFirewall/socketfilterfw"
		exe, err := os.Executable()
		if err != nil {
			return "Could not find this program to remove it from the macOS firewall."
		}
		_ = exec.Command(fw, "--remove", exe).Run()
		return "Removed this program from the macOS firewall list."
	case "linux":
		switch tool := linuxFwTool(); tool {
		case "ufw", "firewalld":
			n := fwClose(dnsRules(tool))
			if n == 0 {
				return fmt.Sprintf("No port 53 rules added by SCOPS in %s. Nothing removed (your own rules are left alone).", tool)
			}
			return fmt.Sprintf("Removed the %d port 53 rule(s) SCOPS had added to %s.", n, tool)
		case "iptables":
			p, _ := exec.LookPath("iptables")
			iptablesRules(p, "scopsDNS", []string{"53"}, []string{"udp", "tcp"}, false)
			return "Removed the SCOPS iptables rules for UDP and TCP 53, if they were there."
		}
	}
	return "No firewall tool found. Nothing to remove."
}

func openGameFirewall() string {
	if runtime.GOOS == "darwin" {
		return "macOS blocks by program, not by port. If the firewall is on, allow PCSX2 in System Settings, Network, Firewall. This window cannot open game ports the way Windows does."
	}
	if os.Geteuid() != 0 {
		return "Game ports not opened (this was not started with your password). Allow UDP 3658 and 10070-10080 if a firewall is on."
	}
	switch tool := linuxFwTool(); tool {
	case "ufw", "firewalld":
		a, k, f := fwOpen(gameRules(tool), "scopsDNS-game")
		return fmt.Sprintf("Linux firewall (%s): %s", tool, fwSummary("UDP 3658 and 10070-10080 for Sockets hosting", a, k, f))
	case "iptables":
		p, _ := exec.LookPath("iptables")
		if !iptablesRules(p, "scopsDNS-game", gamePortStrings(), []string{"udp"}, true) {
			return "iptables did not add the game ports. Allow UDP 3658 and 10070-10080 yourself for Sockets hosting."
		}
		return "Linux firewall (iptables): UDP 3658 and 10070-10080 allowed until reboot."
	}
	return "No firewall tool found. If you use one, allow UDP 3658 and 10070-10080 for Sockets hosting."
}

func closeGameFirewall() string {
	if runtime.GOOS == "darwin" || os.Geteuid() != 0 {
		return ""
	}
	switch tool := linuxFwTool(); tool {
	case "ufw", "firewalld":
		if n := fwClose(gameRules(tool)); n > 0 {
			return fmt.Sprintf("Removed the %d Sockets game-port rule(s) SCOPS had added to %s.", n, tool)
		}
		return ""
	case "iptables":
		p, _ := exec.LookPath("iptables")
		iptablesRules(p, "scopsDNS-game", gamePortStrings(), []string{"udp"}, false)
		return "Removed the SCOPS iptables rules for the game ports, if they were there."
	}
	return ""
}

func openBrowser(u string) {
	user := os.Getenv("SUDO_USER")
	if user == "" || user == "root" {
		user = ""
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		if user != "" {
			cmd = exec.Command("sudo", "-u", user, "open", u)
		} else {
			cmd = exec.Command("open", u)
		}
	default:
		if user != "" {
			if _, err := exec.LookPath("runuser"); err == nil {
				cmd = exec.Command("runuser", "-u", user, "--", "xdg-open", u)
			} else {
				cmd = exec.Command("sudo", "-u", user, "xdg-open", u)
			}
		} else {
			cmd = exec.Command("xdg-open", u)
		}
	}
	env := os.Environ()
	if uid := os.Getenv("SUDO_UID"); uid != "" && os.Getenv("XDG_RUNTIME_DIR") == "" {
		env = append(env, "XDG_RUNTIME_DIR=/run/user/"+uid)
	}
	cmd.Env = env
	_ = cmd.Start()
}

var startMu sync.Mutex

func (s *service) start(mode, addr string) (bool, string) {
	startMu.Lock() // a double click cannot start two listeners
	defer startMu.Unlock()
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return false, "Local DNS is already running. Stop it first."
	}
	s.mu.Unlock()

	ip := myIP()
	target := addr
	if mode == "sockets" {
		target = ip
	}
	port := dnsPort()
	// V8.23: on Ubuntu and most other Linux desktops, systemd-resolved already holds port 53 on 127.0.0.53, and the
	// system then refuses port 53 on all addresses (0.0.0.0) with "address already in use". scopsDNS.py handled this;
	// V8.21/V8.22 did not, so Start local DNS failed there. Same fix as scopsDNS.py: listen on this computer's own
	// address instead. The PS2 only ever asks that address.
	listenIP := net.IPv4zero
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: listenIP, Port: port})
	if err != nil && errors.Is(err, syscall.EADDRINUSE) && ip != "127.0.0.1" {
		listenIP = net.ParseIP(ip)
		udp, err = net.ListenUDP("udp4", &net.UDPAddr{IP: listenIP, Port: port})
		if err == nil {
			s.addLog(fmt.Sprintf("Port %d is busy on all addresses (on Linux usually systemd-resolved on 127.0.0.53); listening on %s only.", port, ip))
		}
	}
	if err != nil {
		hint := "On Mac and Linux, start SCOPS from the terminal so it can ask for your password."
		if errors.Is(err, syscall.EADDRINUSE) {
			hint = fmt.Sprintf("Another program already uses port %d on this computer's address. Check with: sudo lsof -i :%d", port, port)
		}
		return false, fmt.Sprintf("Could not listen on UDP %d (%v). %s", port, err, hint)
	}
	var tcp net.Listener
	tcp, err = net.Listen("tcp4", net.JoinHostPort(listenIP.String(), strconv.Itoa(port)))
	if err != nil {
		// Like scopsDNS.py: UDP is what the PS2 uses, so carry on without TCP.
		tcp = nil
		s.addLog(fmt.Sprintf("TCP %d not available (%v); continuing with UDP only (enough for the PS2).", port, err))
	}
	s.mu.Lock()
	s.udp = udp
	s.tcp = tcp
	s.running = true
	s.ps2 = target
	s.mu.Unlock()
	proto := "UDP/TCP"
	if tcp == nil {
		proto = "UDP"
	}
	s.addLog(fmt.Sprintf("Local DNS on %s %d. Put %s in both DNS boxes.", proto, port, formatIP(ip)))
	if fw := openDNSFirewall(); fw != "" {
		s.addLog(fw)
	}

	go func() {
		buf := make([]byte, 4096)
		for {
			n, addr, err := udp.ReadFromUDP(buf)
			if err != nil {
				return
			}
			pkt := append([]byte(nil), buf[:n]...)
			// V8.23: one goroutine per query (scopsDNS.py uses a thread per query). A forwarded lookup can wait
			// up to 7.5 s on the internet; it no longer holds up the console's game-name lookups behind it.
			go func(pkt []byte, addr *net.UDPAddr) {
				if reply := answerPacket(pkt, addr.IP.String()); reply != nil {
					_, _ = udp.WriteToUDP(reply, addr)
				}
			}(pkt, addr)
		}
	}()
	if tcp != nil {
		go func() {
			for {
				c, err := tcp.Accept()
				if err != nil {
					return
				}
				go handleTCP(c)
			}
		}()
	}

	msg := fmt.Sprintf("Local DNS is running. Put %s in both DNS boxes on the PS2 and keep this open. This does not forward ports. Press Check UPnP only if you are hosting.", formatIP(ip))
	return true, msg
}

func handleTCP(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(8 * time.Second))
	r := bufio.NewReader(c)
	for {
		var n uint16
		if err := binary.Read(r, binary.BigEndian, &n); err != nil {
			return
		}
		data := make([]byte, n)
		if _, err := io.ReadFull(r, data); err != nil {
			return
		}
		reply := answerPacket(data, c.RemoteAddr().(*net.TCPAddr).IP.String())
		if reply == nil {
			return
		}
		_ = binary.Write(c, binary.BigEndian, uint16(len(reply)))
		if _, err := c.Write(reply); err != nil {
			return
		}
		_ = c.SetDeadline(time.Now().Add(8 * time.Second))
	}
}

// endUpnpSession ends the current refresh loop and removes the forwards it held. Caller must not hold s.mu.
func (s *service) endUpnpSession() (hadMaps bool) {
	s.mu.Lock()
	if s.upnpEnd != nil {
		close(s.upnpEnd)
		s.upnpEnd = nil
	}
	w := s.svc
	mapped := append([]int(nil), s.mapped...)
	s.svc = nil
	s.mapped = nil
	s.public = false
	s.mu.Unlock()
	if w != nil {
		for _, p := range mapped {
			if _, desc, ok := getMapping(w, p); ok && strings.HasPrefix(desc, "SCCT") {
				removeMapping(w, p)
			}
		}
	}
	return w != nil
}

func (s *service) mapPorts(client string) {
	// V8.23: one UPnP session at a time. Before, each Check UPnP started its own 20-minute refresh loop, so a host
	// who fixed a typo and pressed Check UPnP again kept two loops, and every 20 minutes the ports were pointed at
	// the old address and then the new one. Now a new check ends the previous loop and removes its forwards first.
	s.mapMu.Lock()
	defer s.mapMu.Unlock()
	if s.endUpnpSession() {
		s.addLog("Previous UPnP forwards removed; checking again.")
	}
	s.mu.Lock()
	myGen := s.gen
	s.mu.Unlock()
	s.addLog(fmt.Sprintf("Looking for a UPnP router to forward UDP 3658 and 10070-10080 to %s...", client))
	pc := myIP()
	if client == pc && runtime.GOOS != "" {
		s.addLog("That address is this computer. Sockets mode is the case that uses this computer. PCAP Bridged uses the PS2 address.")
	}
	cands := []string{pc}
	for ip := range ownIPs() {
		if ip != pc {
			cands = append(cands, ip)
		}
	}
	found := findIGD(cands)
	if len(found) == 0 {
		s.addLog("No UPnP router answered. Turn UPnP on, or forward those ports by hand. You can still host through the relay.")
		return
	}
	var wan *wanSvc
	for loc := range found {
		wan = wanService(loc)
		if wan != nil {
			break
		}
	}
	if wan == nil {
		s.addLog("A UPnP device answered, but it does not offer port forwarding.")
		return
	}
	var okPorts []int
	var bad []string
	for _, p := range gamePorts() {
		ok, why := addMapping(wan, p, client)
		if ok {
			okPorts = append(okPorts, p)
		} else {
			bad = append(bad, why)
		}
	}
	ext := ""
	if r := igdCall(wan, "GetExternalIPAddress", ""); r.ok {
		ext = soapField(r.text, "NewExternalIPAddress")
	}
	name := wan.name
	if name == "" {
		name = "your router"
	}
	s.mu.Lock()
	if s.gen != myGen {
		// Stop was pressed (or the terminal closed) while this check was talking to the router.
		s.mu.Unlock()
		for _, p := range okPorts {
			removeMapping(wan, p)
		}
		s.addLog("Stopped while UPnP was being checked; the forwards it had just added are removed.")
		return
	}
	s.svc = wan
	s.mapped = okPorts
	s.public = !ipPrivate(ext)
	pub := s.public
	s.mu.Unlock()
	if len(okPorts) == 0 {
		why := "no ports mapped"
		if len(bad) > 0 {
			why = bad[0]
		}
		s.addLog(fmt.Sprintf("%s answered UPnP but would not forward to %s: %s", name, client, why))
		s.addLog("Many routers only map a port to the computer that asked (secure mode). Forward UDP 3658 and 10070-10080 by hand.")
		return
	}
	s.addLog(fmt.Sprintf("%s forwarded %d of %d UDP ports to %s (each one read back on that address).", name, len(okPorts), len(gamePorts()), client))
	if pub {
		s.addLog(fmt.Sprintf("Router's internet address is public (%s).", ext))
		if sendOpenFlag() {
			s.addLog(fmt.Sprintf("Told the SCOPS server (%s:%d) this host is open.", serverIP, relayUDP))
		}
	} else {
		shown := ext
		if shown == "" {
			shown = "none reported"
		}
		s.addLog(fmt.Sprintf("Ports are open on this router, but its internet address is %s (not public). The relay still works. The server was not told you are open.", shown))
	}
	for _, line := range bad {
		s.addLog(line)
	}
	end := make(chan struct{})
	s.mu.Lock()
	s.upnpEnd = end
	s.mu.Unlock()
	go s.refresh(client, wan, end)
}

// refreshEvery is 20 minutes (lease is 60). SCOPS_UPNP_REFRESH_SEC shortens it for tests only.
func refreshEvery() time.Duration {
	if v, err := strconv.Atoi(os.Getenv("SCOPS_UPNP_REFRESH_SEC")); err == nil && v > 0 {
		return time.Duration(v) * time.Second
	}
	return 20 * time.Minute
}

func (s *service) refresh(client string, mine *wanSvc, end chan struct{}) {
	t := time.NewTicker(refreshEvery())
	defer t.Stop()
	for {
		select {
		case <-end:
			return
		case <-t.C:
			s.mu.Lock()
			w := s.svc
			s.mu.Unlock()
			if w == nil || w != mine {
				return // stopped, or a newer Check UPnP owns the forwards now
			}
			select {
			case <-end:
				return
			default:
			}
			n := 0
			for _, p := range gamePorts() {
				if ok, _ := addMapping(w, p, client); ok {
					n++
				}
			}
			s.addLog(fmt.Sprintf("UPnP forwards refreshed (%d ports).", n))
			s.mu.Lock()
			pub := s.public
			s.mu.Unlock()
			if pub {
				sendOpenFlag()
			}
		}
	}
}

func (s *service) stop() string {
	s.mu.Lock()
	running := s.running
	hadGame := s.gameFW
	s.gen++
	if s.udp != nil {
		s.udp.Close()
		s.udp = nil
	}
	if s.tcp != nil {
		s.tcp.Close()
		s.tcp = nil
	}
	s.running = false
	s.gameFW = false
	s.mu.Unlock()
	hadMaps := s.endUpnpSession()
	if hadGame {
		if line := closeGameFirewall(); line != "" {
			s.addLog(line)
		}
	}
	if !running && !hadMaps && !hadGame {
		return "Not running."
	}
	return "Stopped. Local DNS is off and forwards this window added are removed."
}

func running() bool {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	return svc.running
}

// --- window ---

const page = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>SCOPS V8.23 - Splinter Cell Chaos Theory</title>
<style>
  body { font: 15px/1.45 system-ui, sans-serif; background:#1b1e24; color:#e8e6e3; margin:0; }
  header { background:#11141a; padding:14px 20px; border-bottom:1px solid #2c313c; }
  h1 { font-size:18px; margin:0; }
  .sub { color:#9aa3b2; font-size:13px; margin-top:2px; }
  main { max-width:720px; margin:0 auto; padding:18px; }
  .card { background:#232833; border:1px solid #343b4a; border-radius:8px; padding:14px 16px; margin:0 0 14px; }
  .row { display:flex; gap:8px; flex-wrap:wrap; align-items:center; }
  button { background:#3b82f6; color:#fff; border:0; border-radius:6px; padding:8px 14px; font:inherit; cursor:pointer; }
  button.ghost { background:#343b4a; }
  button.warn { background:#b45309; }
  button:disabled { opacity:.5; cursor:default; }
  input, select { background:#11141a; color:#e8e6e3; border:1px solid #343b4a; border-radius:6px; padding:8px 10px; font:inherit; }
  .ok { color:#4ade80; } .bad { color:#f87171; } .warn { color:#fbbf24; } .muted { color:#9aa3b2; }
  pre { background:#11141a; border-radius:6px; padding:10px; white-space:pre-wrap; max-height:240px; overflow:auto; font-size:13px; }
  label { display:block; margin:8px 0 4px; color:#9aa3b2; font-size:13px; }
</style>
</head>
<body>
<header>
  <h1>SCOPS V8.23 - Splinter Cell Chaos Theory</h1>
  <div class="sub">Mac / Linux. No extra software. SCOPS server 38.49.212.120. This computer: <span id="myip">…</span></div>
</header>
<main>
  <section class="card">
    <strong>DNS</strong>
    <p class="muted" id="dnshead">Press Check DNS to see which address to put in the PS2.</p>
    <div class="row">
      <button id="check">Check DNS</button>
      <button class="ghost" id="copyip">Copy this computer's address</button>
    </div>
    <pre id="dnsout">Not checked yet.</pre>
  </section>
  <section class="card">
    <strong>Hosting</strong>
    <label>Hosting with</label>
    <select id="mode">
      <option value="ps2">Real PS2</option>
      <option value="pcap">PCSX2 PCAP Bridged</option>
      <option value="sockets">PCSX2 Sockets (this computer)</option>
      <option value="ps3">PS3 with PS2 support (untested)</option>
    </select>
    <label>Console address</label>
    <div class="row">
      <input id="addr" placeholder="192.168.1.240" size="18">
      <button class="ghost" id="find">Find my PS2</button>
    </div>
    <p class="muted">Real PS2 or PCAP Bridged: start the game's online menu, then Find. Sockets uses this computer. Only early PS3s play PS2 games. Hosting from a PS3 has not been tested.</p>
    <div class="row" style="margin-top:10px">
      <button id="start">Start local DNS</button>
      <button id="upnp">Check UPnP</button>
      <button class="ghost" id="router">Open my router</button>
      <button class="warn" id="stop" disabled>Stop</button>
    </div>
    <p id="hoststate" class="muted">Not running. Start local DNS only if Check DNS says the connection is redirected. Check UPnP only if you are hosting.</p>
  </section>
  <section class="card">
    <strong>Log</strong>
    <pre id="log">Ready.</pre>
  </section>
</main>
<script>
const $ = id => document.getElementById(id);
function log(s){ const e=$('log'); e.textContent += '\n' + s; e.scrollTop = e.scrollHeight; }
async function api(path, body){
  const r = await fetch(path, {method: body?'POST':'GET', headers:{'Content-Type':'application/json'}, body: body?JSON.stringify(body):null});
  return r.json();
}
async function refresh(){
  const s = await api('/api/status');
  $('myip').textContent = s.ip || 'no network address';
  $('stop').disabled = !s.dns && !s.upnp;
  $('start').disabled = s.dns;
  if (s.dns && s.upnp) $('hoststate').textContent = 'Local DNS is running and forwards are held. Keep this page open. Closing the terminal removes them.';
  else if (s.dns) $('hoststate').textContent = 'Local DNS is running. Keep this page open. Ports are not forwarded.';
  else if (s.upnp) $('hoststate').textContent = 'Forwards are held. Closing the terminal removes them.';
  else $('hoststate').textContent = 'Not running. Start local DNS only if Check DNS says the connection is redirected.';
  $('hoststate').className = (s.dns || s.upnp) ? 'ok' : 'muted';
  if (s.log && s.log.length) $('log').textContent = s.log.join('\n');
}
$('check').onclick = async () => {
  $('check').disabled = true; $('dnshead').textContent = 'Checking DNS…';
  const r = await api('/api/check');
  $('dnsout').textContent = r.out || '(no output)';
  $('dnshead').textContent = r.ok
    ? 'No hijack seen. Put 38.49.212.120 in both DNS boxes on the PS2. You can close this window.'
    : 'Use local DNS, or try the SCOPS address on the PS2 first. See the lines below.';
  $('dnshead').className = r.ok ? 'ok' : 'warn';
  $('check').disabled = false;
};
$('find').onclick = async () => {
  $('find').disabled = true;
  const r = await api('/api/find');
  $('dnsout').textContent = r.out || '(no output)';
  const m = (r.out||'').match(/(\d+\.\d+\.\d+\.\d+)/);
  if (m && r.ok) $('addr').value = m[1];
  $('find').disabled = false;
};
$('copyip').onclick = async () => {
  const ip = $('myip').textContent;
  try { await navigator.clipboard.writeText(ip); } catch(e) {}
};
$('mode').onchange = () => {
  const m = $('mode').value;
  $('find').textContent = m === 'ps3' ? 'Find my PS3' : 'Find my PS2';
  if (m === 'sockets') { $('addr').value = $('myip').textContent; $('addr').readOnly = true; }
  else { $('addr').readOnly = false; }
};
$('start').onclick = async () => {
  $('start').disabled = true;
  const r = await api('/api/start', {mode: $('mode').value, addr: $('addr').value.trim()});
  $('hoststate').textContent = r.out || '';
  $('hoststate').className = r.ok ? 'ok' : 'bad';
  refresh();
};
$('upnp').onclick = async () => {
  $('upnp').disabled = true;
  const r = await api('/api/upnp', {mode: $('mode').value, addr: $('addr').value.trim()});
  $('hoststate').textContent = r.out || '';
  $('hoststate').className = r.ok ? 'ok' : 'bad';
  $('upnp').disabled = false;
  refresh();
};
$('router').onclick = async () => {
  const r = await api('/api/router');
  $('dnsout').textContent = r.out || '(no output)';
  if (r.url) window.open(r.url, '_blank');
};
$('stop').onclick = async () => { await api('/api/stop'); refresh(); };
refresh(); setInterval(refresh, 3000);
</script>
</body>
</html>`

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func allowed(w http.ResponseWriter, r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || (host != "127.0.0.1" && host != "::1") {
		http.Error(w, "This window only answers this computer.", http.StatusForbidden)
		return false
	}
	k := r.URL.Query().Get("k")
	c, _ := r.Cookie("scops")
	if k == pageToken || (c != nil && c.Value == pageToken) {
		if k == pageToken {
			http.SetCookie(w, &http.Cookie{
				Name: "scops", Value: pageToken, Path: "/",
				HttpOnly: true, SameSite: http.SameSiteStrictMode,
			})
		}
		return true
	}
	http.Error(w, "Open this window from the address printed in the terminal.", http.StatusForbidden)
	return false
}

func defaultGateway() string {
	switch runtime.GOOS {
	case "linux":
		out, err := exec.Command("ip", "route", "show", "default").Output()
		if err != nil {
			return ""
		}
		fields := strings.Fields(string(out))
		for i, f := range fields {
			if f == "via" && i+1 < len(fields) {
				return fields[i+1]
			}
		}
	case "darwin":
		out, err := exec.Command("route", "-n", "get", "default").Output()
		if err != nil {
			return ""
		}
		for _, line := range strings.Split(string(out), "\n") {
			if strings.Contains(line, "gateway:") {
				return strings.TrimSpace(strings.SplitN(line, ":", 2)[1])
			}
		}
	}
	return ""
}

func routerGuide() (string, string) {
	gw := defaultGateway()
	var b strings.Builder
	b.WriteString("Best if you can: forward the ports by hand. You need your router's login.\n")
	if gw != "" {
		b.WriteString("Router page: http://" + gw + "/\n")
	} else {
		b.WriteString("Router page: this computer did not report a gateway. Try http://192.168.1.1/ or the address on the sticker under the router.\n")
	}
	b.WriteString("\nForward these to the console address, as UDP, with a fixed address for that console:\n")
	b.WriteString("  UDP 3658\n  UDP 10070-10080\n")
	b.WriteString("Do not mix a hand-made forward with UPnP on the same ports.\n")
	b.WriteString("On ASUS: leave NAT acceleration on, do not use DMZ, and if you try UPnP turn \"Enable secure UPnP IGD mode\" off.\n")
	b.WriteString("DMZ is a last resort, for a PS2 console only, never a PC, and turn it off after playing.\n")
	url := ""
	if gw != "" {
		url = "http://" + gw + "/"
	}
	return url, b.String()
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--close-firewall" {
		fmt.Println(closeDNSFirewall())
		if line := closeGameFirewall(); line != "" {
			fmt.Println(line)
		}
		return
	}
	tok := make([]byte, 16)
	if _, err := rand.Read(tok); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	pageToken = hex.EncodeToString(tok)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if !allowed(w, r) {
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, page)
	})
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		if !allowed(w, r) {
			return
		}
		svc.mu.Lock()
		upnp := svc.svc != nil
		svc.mu.Unlock()
		writeJSON(w, 200, map[string]any{
			"ip": myIP(), "dns": running(), "upnp": upnp, "log": svc.lines(),
			"server": serverIP, "version": version,
		})
	})
	mux.HandleFunc("/api/check", func(w http.ResponseWriter, r *http.Request) {
		if !allowed(w, r) {
			return
		}
		ok, lines := detectHijack()
		writeJSON(w, 200, map[string]any{"ok": ok, "out": strings.Join(lines, "\n")})
	})
	mux.HandleFunc("/api/find", func(w http.ResponseWriter, r *http.Request) {
		if !allowed(w, r) {
			return
		}
		ok, out := reportFind(myIP())
		writeJSON(w, 200, map[string]any{"ok": ok, "out": out})
	})
	mux.HandleFunc("/api/start", func(w http.ResponseWriter, r *http.Request) {
		if !allowed(w, r) {
			return
		}
		var body struct {
			Mode string `json:"mode"`
			Addr string `json:"addr"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		ok, out := svc.start(body.Mode, strings.TrimSpace(body.Addr))
		writeJSON(w, 200, map[string]any{"ok": ok, "out": out})
	})
	mux.HandleFunc("/api/upnp", func(w http.ResponseWriter, r *http.Request) {
		if !allowed(w, r) {
			return
		}
		var body struct {
			Mode string `json:"mode"`
			Addr string `json:"addr"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		addr := strings.TrimSpace(body.Addr)
		if body.Mode == "sockets" {
			addr = myIP()
			if line := openGameFirewall(); line != "" {
				svc.addLog(line)
				svc.mu.Lock()
				svc.gameFW = true
				svc.mu.Unlock()
			}
		}
		if addr == "" || net.ParseIP(addr) == nil {
			writeJSON(w, 200, map[string]any{"ok": false, "out": "Type the console address first, or pick PCSX2 Sockets."})
			return
		}
		go svc.mapPorts(addr)
		writeJSON(w, 200, map[string]any{"ok": true, "out": "Looking for a UPnP router. This does not start local DNS. Watch the Log."})
	})
	mux.HandleFunc("/api/router", func(w http.ResponseWriter, r *http.Request) {
		if !allowed(w, r) {
			return
		}
		u, out := routerGuide()
		writeJSON(w, 200, map[string]any{"ok": true, "url": u, "out": out})
	})
	mux.HandleFunc("/api/stop", func(w http.ResponseWriter, r *http.Request) {
		if !allowed(w, r) {
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "out": svc.stop()})
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	u := "http://" + ln.Addr().String() + "/?k=" + pageToken
	fmt.Printf("SCOPS %s window: %s\n", version, u)
	fmt.Println("If the browser does not open, paste that address into it.")
	fmt.Println("Leave this running. Closing this terminal removes forwards this window added.")
	fmt.Println("No Python needed.")
	if os.Getenv("SCOPS_NO_BROWSER") != "1" {
		openBrowser(u)
	}
	go func() { _ = http.Serve(ln, mux) }()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	<-sig
	fmt.Println(svc.stop())
	fmt.Println("SCOPS closed.")
}
