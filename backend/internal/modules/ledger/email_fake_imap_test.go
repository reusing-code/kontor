package ledger

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"maps"
	"math/big"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeIMAP serves fixture messages over plain TCP. uid n is the n-th fixture
// of the list. Per-uid behaviour can be changed by the tests.
type fakeIMAP struct {
	ln       net.Listener
	messages map[uint32][]byte

	// listLines are the raw untagged LIST responses; password, when set, is
	// the only one LOGIN accepts. logins records the LOGIN commands.
	listLines []string
	password  string
	logins    []string

	// folders holds messages of named folders; SELECT of any other folder
	// serves messages. rejectBody refuses the full fetch of a uid.
	folders    map[string]map[uint32][]byte
	rejectBody map[uint32]bool

	// received is the arrival date (INTERNALDATE) per folder and uid; a
	// message without one arrived today.
	received map[string]map[uint32]time.Time

	mu           sync.Mutex
	rejectHeader map[uint32]bool
	dropOnHeader map[uint32]bool

	// capabilities is the CAPABILITY answer, uidValidity what SELECT reports.
	// refuse answers commands starting with a key (e.g. "UID MOVE") with NO.
	// deleted holds the \Deleted flags per folder ("" is the default folder),
	// commands everything the clients sent.
	capabilities string
	uidValidity  uint32
	refuse       map[string]bool
	deleted      map[string]map[uint32]bool
	commands     []string

	// preAuthCaps is the CAPABILITY answer before LOGIN (after STARTTLS
	// without STARTTLS and LOGINDISABLED), greetingCaps sends it in the
	// greeting as well, preAuth greets with PREAUTH. starttls (a certificate
	// from newFakeIMAPTLS) makes STARTTLS work; afterSTARTTLS is written in
	// the same write as its OK. loginsTLS records per LOGIN whether it came
	// over TLS.
	preAuthCaps   string
	greetingCaps  bool
	preAuth       bool
	starttls      *tls.Config
	afterSTARTTLS string
	loginsTLS     []bool
}

// fakeIMAPSession is the state of one connection.
type fakeIMAPSession struct {
	selected string
	loggedIn bool
	tls      bool
	// upgrade asks the serve loop to start TLS after the answer.
	upgrade bool
}

// fakeIMAPCert is a self-signed certificate for 127.0.0.1 and a client
// config that trusts it.
func fakeIMAPCert(t *testing.T) (server, client *tls.Config) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "fake imap"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	server = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}
	return server, &tls.Config{RootCAs: pool}
}

// newFakeIMAPTLS is a fake that offers STARTTLS and refuses LOGIN in clear
// text, with the client config that trusts its certificate.
func newFakeIMAPTLS(t *testing.T, fixtures ...string) (*fakeIMAP, *tls.Config) {
	t.Helper()
	f := newFakeIMAP(t, fixtures...)
	server, client := fakeIMAPCert(t)
	f.configure(func(f *fakeIMAP) {
		f.starttls = server
		f.preAuthCaps = "IMAP4rev1 STARTTLS LOGINDISABLED"
	})
	return f, client
}

// preAuthCapabilities is the CAPABILITY answer before LOGIN. Callers hold f.mu.
func (f *fakeIMAP) preAuthCapabilities(onTLS bool) string {
	if !onTLS {
		return f.preAuthCaps
	}
	kept := slices.DeleteFunc(strings.Fields(f.preAuthCaps), func(c string) bool {
		return strings.EqualFold(c, "STARTTLS") || strings.EqualFold(c, "LOGINDISABLED")
	})
	return strings.Join(kept, " ")
}

func newFakeIMAP(t *testing.T, fixtures ...string) *fakeIMAP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	f := &fakeIMAP{ln: ln, messages: map[uint32][]byte{}, rejectHeader: map[uint32]bool{}, rejectBody: map[uint32]bool{}, dropOnHeader: map[uint32]bool{},
		capabilities: "IMAP4rev1 UIDPLUS MOVE", preAuthCaps: "IMAP4rev1", uidValidity: 1, refuse: map[string]bool{}, deleted: map[string]map[uint32]bool{}}
	for i, name := range fixtures {
		raw, err := os.ReadFile(fixturePath(name))
		if err != nil {
			t.Fatalf("read fixture: %v", err)
		}
		f.messages[uint32(i+1)] = raw
	}
	t.Cleanup(func() { ln.Close() })
	go f.accept()
	return f
}

// addFolder serves the raw messages as uid 1..n of the named folder.
func (f *fakeIMAP) addFolder(name string, raws ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.folders == nil {
		f.folders = map[string]map[uint32][]byte{}
	}
	msgs := map[uint32][]byte{}
	for i, raw := range raws {
		msgs[uint32(i+1)] = []byte(strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\n", "\r\n"))
	}
	f.folders[name] = msgs
}

// file puts a message that arrived at the given time into a named folder now
// and returns its uid, the next one of the folder.
func (f *fakeIMAP) file(folder, raw string, received time.Time) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	uid := uint32(1)
	for existing := range f.folders[folder] {
		uid = max(uid, existing+1)
	}
	f.folders[folder][uid] = []byte(strings.ReplaceAll(raw, "\n", "\r\n"))
	if f.received == nil {
		f.received = map[string]map[uint32]time.Time{}
	}
	if f.received[folder] == nil {
		f.received[folder] = map[uint32]time.Time{}
	}
	f.received[folder][uid] = received
	return uid
}

// search answers the criteria UID <from>:*, SINCE and HEADER. Callers hold
// f.mu.
func (f *fakeIMAP) search(name string, messages map[uint32][]byte, command string) []uint32 {
	uids := slices.Sorted(maps.Keys(messages))
	if strings.HasPrefix(command, "UID SEARCH HEADER") {
		return slices.DeleteFunc(uids, func(uid uint32) bool {
			return !bytes.Contains(headerBlock(messages[uid]), []byte(fakeLastQuoted(command)))
		})
	}
	args := strings.Fields(strings.TrimPrefix(command, "UID SEARCH"))
	for i := 0; i+1 < len(args) && len(uids) > 0; i += 2 {
		switch args[i] {
		case "UID":
			n, _ := strconv.ParseUint(strings.TrimSuffix(args[i+1], ":*"), 10, 32)
			// * is the highest uid, and a range may be written backwards:
			// n:* always contains the last message
			from := min(uint32(n), uids[len(uids)-1])
			uids = slices.DeleteFunc(uids, func(uid uint32) bool { return uid < from })
		case "SINCE":
			since, _ := time.Parse("2-Jan-2006", args[i+1])
			uids = slices.DeleteFunc(uids, func(uid uint32) bool {
				received, ok := f.received[name][uid]
				return ok && received.Before(since)
			})
		}
	}
	return uids
}

func (f *fakeIMAP) host() (string, int) {
	addr := f.ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port
}

func (f *fakeIMAP) set(m map[uint32]bool, uid uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m[uid] = true
}

// box returns the messages of a folder; any folder without its own messages
// is the default one. Callers hold f.mu.
func (f *fakeIMAP) box(name string) (string, map[uint32][]byte) {
	if msgs, ok := f.folders[name]; ok {
		return name, msgs
	}
	return "", f.messages
}

// uids lists the messages of a folder ("" for the default folder).
func (f *fakeIMAP) uids(folder string) []uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, msgs := f.box(folder)
	return slices.Sorted(maps.Keys(msgs))
}

// sent returns the recorded commands that start with the prefix.
func (f *fakeIMAP) sent(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.commands {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// configure changes the fake's settings under its lock.
func (f *fakeIMAP) configure(fn func(*fakeIMAP)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeIMAP) setRefuse(prefix string, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refuse[prefix] = on
}

func (f *fakeIMAP) accept() {
	for {
		conn, err := f.ln.Accept()
		if err != nil {
			return
		}
		go f.serve(conn)
	}
}

// fakeUIDArg reads the uid of `UID <VERB> <uid> ...`.
func fakeUIDArg(command string) uint32 {
	fields := strings.Fields(command)
	if len(fields) < 3 {
		return 0
	}
	n, _ := strconv.ParseUint(fields[2], 10, 32)
	return uint32(n)
}

func fakeLastQuoted(command string) string {
	command = strings.TrimSuffix(command, `"`)
	return command[strings.LastIndex(command, `"`)+1:]
}

func (f *fakeIMAP) serve(conn net.Conn) {
	defer func() { conn.Close() }()
	r := bufio.NewReader(conn)
	write := func(format string, args ...any) { _, _ = fmt.Fprintf(conn, format, args...) }
	f.mu.Lock()
	greeting := "* OK ready\r\n"
	switch {
	case f.preAuth:
		greeting = "* PREAUTH ready\r\n"
	case f.greetingCaps:
		greeting = "* OK [CAPABILITY " + f.preAuthCaps + "] ready\r\n"
	}
	cert := f.starttls
	f.mu.Unlock()
	write("%s", greeting)
	session := &fakeIMAPSession{}
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		tag, command, _ := strings.Cut(strings.TrimSpace(line), " ")
		if f.handle(conn, write, tag, command, session) {
			return
		}
		if session.upgrade {
			tlsConn := tls.Server(conn, cert)
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn, r = tlsConn, bufio.NewReader(tlsConn)
			session.upgrade, session.tls = false, true
		}
	}
}

// handle answers one command and reports whether the connection ends.
func (f *fakeIMAP) handle(conn net.Conn, write func(string, ...any), tag, command string, session *fakeIMAPSession) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.HasPrefix(command, "LOGIN") {
		f.commands = append(f.commands, command)
	}
	for prefix, on := range f.refuse {
		if on && strings.HasPrefix(command, prefix) {
			write("%s NO refused, not OK\r\n", tag)
			return false
		}
	}
	selected := &session.selected
	name, messages := f.box(*selected)
	switch {
	case strings.HasPrefix(command, "LOGIN"):
		f.logins = append(f.logins, command)
		f.loginsTLS = append(f.loginsTLS, session.tls)
		if f.password != "" && !strings.HasSuffix(command, ` "`+f.password+`"`) {
			write("%s NO [AUTHENTICATIONFAILED] Invalid credentials\r\n", tag)
			return false
		}
		session.loggedIn = true
		write("%s OK done\r\n", tag)
	case strings.HasPrefix(command, "STARTTLS"):
		if f.starttls == nil || session.tls {
			write("%s BAD unknown\r\n", tag)
			return false
		}
		// one write, so an injected line arrives together with the OK
		_, _ = conn.Write([]byte(tag + " OK begin TLS\r\n" + f.afterSTARTTLS))
		session.upgrade = true
	case strings.HasPrefix(command, "CAPABILITY"):
		caps := f.capabilities
		if !session.loggedIn {
			caps = f.preAuthCapabilities(session.tls)
		}
		write("* CAPABILITY %s\r\n%s OK done\r\n", caps, tag)
	case strings.HasPrefix(command, "SELECT"):
		*selected = fakeLastQuoted(command)
		write("* OK [UIDVALIDITY %d] UIDs valid\r\n%s OK [READ-WRITE] done\r\n", f.uidValidity, tag)
	case strings.HasPrefix(command, "LIST"):
		for _, l := range f.listLines {
			write("%s\r\n", l)
		}
		write("%s OK done\r\n", tag)
	case strings.HasPrefix(command, "UID SEARCH"):
		found := f.search(name, messages, command)
		uids := make([]string, len(found))
		for i, uid := range found {
			uids[i] = strconv.Itoa(int(uid))
		}
		write("* SEARCH %s\r\n%s OK done\r\n", strings.Join(uids, " "), tag)
	case strings.HasPrefix(command, "UID FETCH"):
		uid := fakeUIDArg(command)
		raw, ok := messages[uid]
		header := strings.Contains(command, "HEADER")
		switch {
		case !ok, header && f.rejectHeader[uid], !header && f.rejectBody[uid]:
			write("%s NO fetch failed\r\n", tag)
		case header && f.dropOnHeader[uid]:
			return true
		default:
			data := raw
			if header {
				data = append(headerBlock(raw), '\r', '\n', '\r', '\n')
			}
			write("* %d FETCH (UID %d BODY[] {%d}\r\n", uid, uid, len(data))
			_, _ = conn.Write(data)
			write(")\r\n%s OK done\r\n", tag)
		}
	case strings.HasPrefix(command, "UID MOVE"), strings.HasPrefix(command, "UID COPY"):
		uid := fakeUIDArg(command)
		target, ok := f.folders[fakeLastQuoted(command)]
		if !ok {
			write("%s NO [TRYCREATE] no such mailbox\r\n", tag)
			return false
		}
		if raw, ok := messages[uid]; ok {
			next := uint32(1)
			for existing := range target {
				next = max(next, existing+1)
			}
			target[next] = raw
			if strings.HasPrefix(command, "UID MOVE") {
				delete(messages, uid)
			}
		}
		write("%s OK done\r\n", tag)
	case strings.HasPrefix(command, "UID STORE"):
		if f.deleted[name] == nil {
			f.deleted[name] = map[uint32]bool{}
		}
		f.deleted[name][fakeUIDArg(command)] = strings.Contains(command, `+FLAGS.SILENT (\Deleted)`)
		write("%s OK done\r\n", tag)
	case strings.HasPrefix(command, "UID EXPUNGE"):
		if uid := fakeUIDArg(command); f.deleted[name][uid] {
			delete(messages, uid)
			delete(f.deleted[name], uid)
		}
		write("%s OK done\r\n", tag)
	case strings.HasPrefix(command, "EXPUNGE"):
		for uid := range f.deleted[name] {
			delete(messages, uid)
		}
		delete(f.deleted, name)
		write("%s OK done\r\n", tag)
	case strings.HasPrefix(command, "LOGOUT"):
		write("* BYE\r\n%s OK done\r\n", tag)
		return true
	default:
		write("%s BAD unknown\r\n", tag)
	}
	return false
}
