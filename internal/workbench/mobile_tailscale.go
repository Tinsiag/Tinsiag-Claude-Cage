package workbench

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Lee-xeo/Claude-Cage/internal/desktopclient"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
	"github.com/Lee-xeo/Claude-Cage/internal/remotelink"
)

// Phones signed in to the same Tailscale account as this computer can connect
// without a pairing code. Tailscale itself says who is calling. This uses the
// computer's own Tailscale app and is separate from the node inside the VM.

const (
	tailscaleOff     = "off"
	tailscaleMissing = "missing"
	tailscaleStopped = "stopped"
	tailscaleTagged  = "tagged"
	tailscaleReady   = "ready"
	tailscaleFailed  = "failed"
)

type tailscaleNode struct {
	User      int64
	Tagged    bool
	Name      string
	Addresses []netip.Addr
}

type tailscaleCaller struct {
	Node   string
	User   int64
	Name   string
	System string
	Tagged bool
	Shared bool
}

// A phone that Tailscale recognizes but this computer does not let in: the user
// removed it, or it still has to be allowed here.
type heldPhone struct {
	ID      string                 `json:"id"`
	Pin     string                 `json:"pin"`
	Node    string                 `json:"node"`
	Device  *mobilelink.DeviceInfo `json:"device,omitempty"`
	Removed bool                   `json:"removed,omitempty"`
	At      time.Time              `json:"at"`
}

type tailscaleStore struct {
	Version int           `json:"version"`
	Enabled bool          `json:"enabled"`
	Seed    []byte        `json:"seed,omitempty"`
	Devices []phoneRecord `json:"devices,omitempty"`
	Held    []heldPhone   `json:"held,omitempty"`
}

// Guarded by mobilePairing.mu, except the functions, which only tests replace.
type tailscaleDirect struct {
	enabled   bool
	seed      []byte
	held      []heldPhone
	state     string
	name      string
	addresses []netip.Addr
	broken    bool
	cancel    context.CancelFunc
	done      chan struct{}

	run        func(ctx context.Context, args ...string) ([]byte, error)
	interfaces func() []netip.Addr
	listen     func(address netip.Addr) (net.Listener, error)
	guestNode  func() bool
}

var errNoTailscale = errors.New("tailscale is not installed")

func (s *Server) tailscaleFile() string { return filepath.Join(s.profile, "mobile-tailscale.json") }

func tailscaleCLI() (string, error) {
	var places []string
	switch runtime.GOOS {
	case "windows":
		root := os.Getenv("ProgramFiles")
		if root == "" {
			root = `C:\Program Files`
		}
		places = []string{filepath.Join(root, "Tailscale", "tailscale.exe")}
	case "darwin":
		places = []string{"/Applications/Tailscale.app/Contents/MacOS/Tailscale", "/opt/homebrew/bin/tailscale", "/usr/local/bin/tailscale"}
	default:
		places = []string{"/usr/bin/tailscale", "/usr/local/bin/tailscale"}
	}
	for _, path := range places {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path, nil
		}
	}
	if path, err := exec.LookPath("tailscale"); err == nil && filepath.IsAbs(path) {
		return path, nil
	}
	return "", errNoTailscale
}

func runTailscale(ctx context.Context, args ...string) ([]byte, error) {
	path, err := tailscaleCLI()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	if runtime.GOOS == "darwin" {
		// The Mac app is also its own command-line tool.
		cmd.Env = append(os.Environ(), "TAILSCALE_BE_CLI=1")
	}
	host.HideCommandWindow(cmd)
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

func tailnetInterfaces() []netip.Addr {
	list, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var found []netip.Addr
	for _, item := range list {
		if prefix, err := netip.ParsePrefix(item.String()); err == nil && mobilelink.TailnetAddress(prefix.Addr()) {
			found = append(found, prefix.Addr().Unmap())
		}
	}
	slices.SortFunc(found, netip.Addr.Compare)
	return slices.Compact(found)
}

func (d *tailscaleDirect) defaults(s *Server) {
	if d.run == nil {
		d.run = runTailscale
	}
	if d.interfaces == nil {
		d.interfaces = tailnetInterfaces
	}
	if d.listen == nil {
		d.listen = func(address netip.Addr) (net.Listener, error) {
			return net.Listen("tcp", netip.AddrPortFrom(address, mobilelink.DirectPort).String())
		}
	}
	if d.guestNode == nil {
		d.guestNode = s.tailnetPluginInstalled
	}
}

func readTailscaleSelf(raw []byte) (tailscaleNode, error) {
	var status struct {
		BackendState string
		Self         *struct {
			HostName, DNSName string
			UserID            int64
			TailscaleIPs      []netip.Addr
			Tags              []string
		}
	}
	if err := json.Unmarshal(raw, &status); err != nil {
		return tailscaleNode{}, errors.New("unreadable Tailscale status")
	}
	if status.BackendState != "Running" || status.Self == nil || status.Self.UserID == 0 || len(status.Self.TailscaleIPs) == 0 {
		return tailscaleNode{}, errors.New("Tailscale is not connected")
	}
	node := tailscaleNode{User: status.Self.UserID, Tagged: len(status.Self.Tags) > 0, Name: strings.TrimSuffix(status.Self.DNSName, ".")}
	if node.Name == "" {
		node.Name = status.Self.HostName
	}
	for _, address := range status.Self.TailscaleIPs {
		if mobilelink.TailnetAddress(address) {
			node.Addresses = append(node.Addresses, address.Unmap())
		}
	}
	return node, nil
}

func readTailscaleCaller(raw []byte) (tailscaleCaller, error) {
	var reply struct {
		Node *struct {
			StableID           string
			Name, ComputedName string
			User, Sharer       int64
			Tags               []string
			Hostinfo           struct{ OS string }
		}
		UserProfile *struct{ ID int64 }
	}
	if err := json.Unmarshal(raw, &reply); err != nil || reply.Node == nil || reply.Node.StableID == "" || reply.Node.User == 0 {
		return tailscaleCaller{}, errors.New("unreadable Tailscale identity")
	}
	node := reply.Node
	caller := tailscaleCaller{Node: node.StableID, User: node.User, Name: node.ComputedName, System: strings.ToLower(node.Hostinfo.OS), Tagged: len(node.Tags) > 0,
		Shared: node.Sharer != 0 || reply.UserProfile != nil && reply.UserProfile.ID != node.User}
	if caller.Name == "" {
		caller.Name, _, _ = strings.Cut(node.Name, ".")
	}
	caller.Name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, caller.Name)
	if len(caller.Name) > 80 {
		caller.Name = strings.ToValidUTF8(caller.Name[:80], "")
	}
	return caller, nil
}

// admitTailscale returns "" for a phone of this computer's own account.
func (s *Server) admitTailscale(ctx context.Context, remote netip.AddrPort, pin string) string {
	d := &s.phones.direct
	if !mobilelink.TailnetAddress(remote.Addr()) {
		return mobilelink.DirectOtherAccount
	}
	raw, err := d.run(ctx, "status", "--json", "--peers=false")
	if err != nil {
		return mobilelink.DirectBusy
	}
	self, err := readTailscaleSelf(raw)
	if err != nil {
		return mobilelink.DirectBusy
	}
	// A virtual machine on this computer reaches the network through the
	// computer's own address. It must not pass for one of the user's phones.
	if self.Tagged || slices.Contains(self.Addresses, remote.Addr()) || slices.Contains(d.interfaces(), remote.Addr()) {
		return mobilelink.DirectNotPhone
	}
	raw, err = d.run(ctx, "whois", "--json", remote.String())
	if err != nil {
		return mobilelink.DirectOtherAccount
	}
	caller, err := readTailscaleCaller(raw)
	if err != nil || caller.User != self.User || caller.Tagged || caller.Shared {
		return mobilelink.DirectOtherAccount
	}
	if caller.System != "android" && caller.System != "ios" {
		return mobilelink.DirectNotPhone
	}
	guest := d.guestNode()

	_, unlocked := s.account.access()
	p := &s.phones
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || !d.enabled {
		return mobilelink.DirectBusy
	}
	for _, slot := range p.slots {
		if slot.record.Node == caller.Node && slot.record.Pin == pin {
			return ""
		}
	}
	for _, held := range d.held {
		if held.Node == caller.Node || held.Pin == pin {
			if held.Removed {
				return mobilelink.DirectRemoved
			}
			return mobilelink.DirectConfirm
		}
	}
	// Trusting a new phone is the same decision as showing a pairing code, so
	// the workbench has to be unlocked for it.
	if !unlocked {
		return mobilelink.DirectLocked
	}
	record := phoneRecord{ID: newPhoneID(), Pin: pin, Node: caller.Node, PairedAt: time.Now().UTC()}
	if caller.Name != "" {
		platform := "android"
		if caller.System == "ios" {
			platform = "ios"
		}
		record.Device = &mobilelink.DeviceInfo{Platform: platform, Model: caller.Name}
	}
	if guest {
		// The VM can be a node of the same account and can claim to be a phone.
		// Only the user can tell them apart, once, on this computer.
		p.holdPhoneLocked(record, false)
		if err := s.savePhones(p.recordsLocked()); err != nil {
			return mobilelink.DirectBusy
		}
		return mobilelink.DirectConfirm
	}
	return s.trustTailscaleLocked(record)
}

func (s *Server) trustTailscaleLocked(record phoneRecord) string {
	p := &s.phones
	records := make([]phoneRecord, 0, len(p.slots)+1)
	replaced := -1
	for i, slot := range p.slots {
		// The same phone after reinstalling the app has a new key.
		if slot.record.Node == record.Node {
			replaced = i
			continue
		}
		records = append(records, slot.record)
	}
	if len(records) >= maxPairedPhones {
		return mobilelink.DirectFull
	}
	if err := s.savePhones(append(records, record)); err != nil {
		return mobilelink.DirectBusy
	}
	if replaced >= 0 {
		if old := p.slots[replaced]; old.serving != nil {
			old.serving()
		}
		p.slots = slices.Delete(p.slots, replaced, replaced+1)
	}
	s.attachDirectLocked(record)
	return ""
}

func (s *Server) attachDirectLocked(record phoneRecord) {
	life, cancel := context.WithCancel(context.Background())
	s.phones.slots = append(s.phones.slots, &phoneSlot{record: record, serving: cancel, life: life})
	s.ensurePowerLocked()
}

// holdPhoneLocked keeps a phone out until the user allows it here. Phones that
// used a pairing code are simply forgotten.
func (p *mobilePairing) holdPhoneLocked(record phoneRecord, removed bool) {
	if record.Node == "" {
		return
	}
	d := &p.direct
	d.held = slices.DeleteFunc(d.held, func(held heldPhone) bool { return held.Node == record.Node || held.Pin == record.Pin })
	d.held = append(d.held, heldPhone{ID: newPhoneID(), Pin: record.Pin, Node: record.Node, Device: record.Device, Removed: removed, At: time.Now().UTC()})
	// Forget the oldest request first. A removed phone stays out.
	for len(d.held) > 32 {
		oldest := slices.IndexFunc(d.held, func(held heldPhone) bool { return !held.Removed })
		d.held = slices.Delete(d.held, max(oldest, 0), max(oldest, 0)+1)
	}
}

func (s *Server) saveDirectPhonesLocked(devices []phoneRecord) error {
	d := &s.phones.direct
	if !d.enabled && len(d.seed) == 0 && len(devices) == 0 && len(d.held) == 0 {
		return nil
	}
	return writePrivate(s.tailscaleFile(), tailscaleStore{Version: 1, Enabled: d.enabled, Seed: d.seed, Devices: devices, Held: d.held})
}

func (s *Server) restoreTailscale() {
	b, err := os.ReadFile(s.tailscaleFile())
	if os.IsNotExist(err) {
		return
	}
	var store tailscaleStore
	valid := err == nil && json.Unmarshal(b, &store) == nil && store.Version == 1 && len(store.Devices) <= maxPairedPhones &&
		(len(store.Seed) == ed25519.SeedSize || len(store.Seed) == 0 && !store.Enabled)
	for _, record := range store.Devices {
		valid = valid && record.ID != "" && record.Node != "" && remotelink.ValidPin(record.Pin)
	}
	p := &s.phones
	p.mu.Lock()
	defer p.mu.Unlock()
	if !valid {
		p.direct.broken = true
		diagnostics.Log("warn", "mobile-remote", "saved Tailscale phones could not be read")
		return
	}
	if p.closed {
		return
	}
	p.direct.enabled, p.direct.seed, p.direct.held = store.Enabled, store.Seed, store.Held
	for _, record := range store.Devices {
		if len(p.slots) < maxPairedPhones {
			s.attachDirectLocked(record)
		}
	}
	if store.Enabled {
		s.startTailscaleLocked()
	}
}

func (s *Server) startTailscaleLocked() {
	d := &s.phones.direct
	if d.cancel != nil || s.phones.closed {
		return
	}
	d.defaults(s)
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel, d.done, d.state = cancel, make(chan struct{}), tailscaleStopped
	done := d.done
	go func() {
		defer close(done)
		s.serveTailscale(ctx)
	}()
}

func (s *Server) stopTailscale() {
	p := &s.phones
	p.mu.Lock()
	done := s.stopTailscaleLocked()
	p.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (s *Server) stopTailscaleLocked() <-chan struct{} {
	d := &s.phones.direct
	if d.cancel == nil {
		return nil
	}
	d.cancel()
	done := d.done
	d.cancel, d.done, d.state, d.name, d.addresses = nil, nil, tailscaleOff, "", nil
	return done
}

// serveTailscale follows the computer's Tailscale addresses and listens only on
// those, never on other networks.
func (s *Server) serveTailscale(ctx context.Context) {
	p := &s.phones
	d := &p.direct
	var known, seen []netip.Addr
	var retry time.Time
	var stop context.CancelFunc
	var ended <-chan struct{}
	halt := func() {
		if stop != nil {
			stop()
			<-ended
			stop, ended = nil, nil
		}
		known = nil
	}
	defer halt()
	report := func(state, name string, addresses []netip.Addr) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if ctx.Err() == nil {
			d.state, d.name, d.addresses = state, name, addresses
		}
	}
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		current := d.interfaces()
		broken := false
		select {
		case <-ended:
			broken = ended != nil
		default:
		}
		// Asking Tailscale starts a program, so an unchanged computer is asked
		// again only now and then.
		if broken || !slices.Equal(current, seen) || known == nil && !time.Now().Before(retry) {
			halt()
			seen, retry = current, time.Now().Add(30*time.Second)
			state, node, listeners := s.openTailscale(ctx, current)
			report(state, node.Name, node.Addresses)
			if len(listeners) > 0 {
				serving, cancel := context.WithCancel(ctx)
				finished := make(chan struct{})
				stop, ended, known = cancel, finished, current
				go s.runTailscale(serving, cancel, listeners, finished)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Server) openTailscale(ctx context.Context, current []netip.Addr) (string, tailscaleNode, []net.Listener) {
	d := &s.phones.direct
	raw, err := d.run(ctx, "status", "--json", "--peers=false")
	if errors.Is(err, errNoTailscale) {
		return tailscaleMissing, tailscaleNode{}, nil
	}
	if err != nil {
		return tailscaleStopped, tailscaleNode{}, nil
	}
	node, err := readTailscaleSelf(raw)
	if err != nil {
		return tailscaleStopped, tailscaleNode{}, nil
	}
	if node.Tagged {
		return tailscaleTagged, node, nil
	}
	var listeners []net.Listener
	for _, address := range node.Addresses {
		if !slices.Contains(current, address) {
			continue
		}
		listener, err := d.listen(address)
		if err != nil {
			diagnostics.Log("warn", "mobile-remote", "Tailscale listener failed: "+err.Error())
			continue
		}
		listeners = append(listeners, listener)
	}
	if len(listeners) == 0 {
		return tailscaleFailed, node, nil
	}
	return tailscaleReady, node, listeners
}

func (s *Server) runTailscale(ctx context.Context, cancel context.CancelFunc, listeners []net.Listener, finished chan<- struct{}) {
	defer close(finished)
	ends := make(chan struct{}, len(listeners))
	policy := mobilelink.DirectHost{Identity: s.tailscaleIdentity, Admit: s.admitTailscale, Serve: s.serveTailscalePhone}
	for _, listener := range listeners {
		go func() {
			_ = mobilelink.ServeDirect(ctx, listener, policy)
			ends <- struct{}{}
			cancel()
		}()
	}
	for range listeners {
		<-ends
	}
}

func (s *Server) tailscaleIdentity() (*remotelink.Identity, error) {
	s.phones.mu.Lock()
	seed := slices.Clone(s.phones.direct.seed)
	s.phones.mu.Unlock()
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("no Tailscale identity")
	}
	return remotelink.IdentityFromKey(ed25519.NewKeyFromSeed(seed))
}

func (s *Server) serveTailscalePhone(ctx context.Context, pin string, serve func(context.Context, *mobilelink.Workbench) error) {
	p := &s.phones
	b, err := mobilelink.OpenWorkbench(ctx, s.origin, s.issueTicket())
	if err != nil {
		return
	}
	defer b.Close()
	p.mu.Lock()
	index := slices.IndexFunc(p.slots, func(slot *phoneSlot) bool { return slot.record.Node != "" && slot.record.Pin == pin })
	if index < 0 || p.closed || !p.direct.enabled || ctx.Err() != nil {
		p.mu.Unlock()
		return
	}
	slot := p.slots[index]
	room, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(slot.life, cancel)()
	// The phone replaces its own earlier connection after changing networks.
	if slot.leave != nil {
		slot.leave()
	}
	proof := randomToken()
	slot.roomProof, slot.roomCtx, slot.leave = proof, room, cancel
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if slot.roomProof == proof {
			slot.roomProof, slot.roomCtx, slot.leave = "", nil, nil
		}
	}()
	b.SetPhoneRoom(proof)
	_ = serve(room, b)
}

type tailscalePhoneView struct {
	ID      string                 `json:"id"`
	Device  *mobilelink.DeviceInfo `json:"device"`
	Removed bool                   `json:"removed,omitempty"`
}

func (s *Server) tailscaleView() map[string]any {
	p := &s.phones
	p.mu.Lock()
	defer p.mu.Unlock()
	d := &p.direct
	state := d.state
	if state == "" {
		state = tailscaleOff
	}
	held := make([]tailscalePhoneView, 0, len(d.held))
	for _, phone := range d.held {
		held = append(held, tailscalePhoneView{phone.ID, phone.Device, phone.Removed})
	}
	addresses := make([]string, 0, len(d.addresses))
	for _, address := range d.addresses {
		addresses = append(addresses, address.String())
	}
	return map[string]any{"enabled": d.enabled, "state": state, "name": d.name, "addresses": addresses, "port": mobilelink.DirectPort, "waiting": held, "broken": d.broken}
}

// Only the user at this computer decides who may connect without a code. An
// agent or a phone must not open that door for itself.
func (s *Server) ownsTailscale(w http.ResponseWriter, r *http.Request) bool {
	if !s.hasTrustedView(r) || desktopclient.RequestInitiator(r) == desktopclient.JobInitiatorAgent || s.pairedPhoneRoom(r) != nil {
		http.Error(w, "请在电脑的 Cage 桌面窗口更改", http.StatusForbidden)
		return false
	}
	return true
}

func (s *Server) setTailscale(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Enabled bool `json:"enabled"`
	}
	if !s.ownsTailscale(w, r) || !readJSON(w, r, &input, 256) {
		return
	}
	if _, ok := s.account.access(); !ok {
		http.Error(w, "请先解锁 Cage", http.StatusLocked)
		return
	}
	p := &s.phones
	p.mu.Lock()
	d := &p.direct
	if p.closed {
		p.mu.Unlock()
		http.Error(w, "服务正在关闭", http.StatusServiceUnavailable)
		return
	}
	previous, seed := d.enabled, d.seed
	d.enabled = input.Enabled
	if input.Enabled && len(d.seed) != ed25519.SeedSize {
		d.seed = make([]byte, ed25519.SeedSize)
		if _, err := io.ReadFull(rand.Reader, d.seed); err != nil {
			d.enabled, d.seed = previous, seed
			p.mu.Unlock()
			requestError(w, err)
			return
		}
	}
	if err := s.savePhones(p.recordsLocked()); err != nil {
		d.enabled, d.seed = previous, seed
		p.mu.Unlock()
		requestError(w, err)
		return
	}
	d.broken = false
	var done <-chan struct{}
	if input.Enabled {
		s.startTailscaleLocked()
	} else {
		done = s.stopTailscaleLocked()
	}
	p.mu.Unlock()
	if done != nil {
		<-done
	}
	jsonReply(w, map[string]any{"tailscale": s.tailscaleView()})
}

// allowTailscalePhone lets a held phone in. The phone still has to be the same
// Tailscale device with the same key when it connects.
func (s *Server) allowTailscalePhone(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID string `json:"id"`
	}
	if !s.ownsTailscale(w, r) || !readJSON(w, r, &input, 256) {
		return
	}
	if _, ok := s.account.access(); !ok {
		http.Error(w, "请先解锁 Cage", http.StatusLocked)
		return
	}
	p := &s.phones
	p.mu.Lock()
	index := slices.IndexFunc(p.direct.held, func(held heldPhone) bool { return held.ID == input.ID })
	if index < 0 || p.closed {
		p.mu.Unlock()
		http.Error(w, "未找到这部手机", http.StatusNotFound)
		return
	}
	held := p.direct.held[index]
	before := slices.Clone(p.direct.held)
	p.direct.held = slices.Delete(p.direct.held, index, index+1)
	reason := s.trustTailscaleLocked(phoneRecord{ID: newPhoneID(), Pin: held.Pin, Node: held.Node, Device: held.Device, PairedAt: time.Now().UTC()})
	if reason != "" {
		p.direct.held = before
	}
	p.mu.Unlock()
	switch reason {
	case "":
	case mobilelink.DirectFull:
		http.Error(w, "最多可同时配对 "+strconv.Itoa(maxPairedPhones)+" 台设备，请先移除不需要的设备", http.StatusConflict)
		return
	default:
		http.Error(w, "无法保存，请重试", http.StatusInternalServerError)
		return
	}
	jsonReply(w, map[string]any{"tailscale": s.tailscaleView()})
}
