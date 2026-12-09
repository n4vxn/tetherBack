// Package tui implements the full-screen Bubble Tea dashboard.
package tui

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"tetherback/internal/app"
	"tetherback/internal/config"
	"tetherback/internal/history"
	"tetherback/internal/report"
	"tetherback/pkg/installer"
	"tetherback/pkg/usbmux"
)

type Options struct {
	App      *app.App
	Mux      *usbmux.Client
	Device   usbmux.Device
	CAURL    string
	Config   *config.Store
	History  *history.Store
	HTTPPort int
	Report   func(context.Context, usbmux.Device, string, []string) (string, error)
	Logf     func(string, ...any)
}

type tickMsg time.Time
type doctorMsg struct{ lines []string }
type actionMsg struct{ text string }
type devicesMsg struct{ devices []usbmux.Device }
type historyMsg struct{ entries []history.Entry }
type historyReloadMsg struct{}

var (
	titleStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("205"))
	tabActive  = lipgloss.NewStyle().Bold(true).Padding(0, 1).Foreground(lipgloss.Color("15")).Background(lipgloss.Color("62"))
	tabIdle    = lipgloss.NewStyle().Padding(0, 1).Foreground(lipgloss.Color("250"))
	boxStyle   = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1)
	okStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	warnStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	failStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	dimStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	cursor     = lipgloss.NewStyle().Foreground(lipgloss.Color("205")).Bold(true)
)

var tabs = []string{"Main", "Doctor", "Traffic", "Devices", "History"}

type Model struct {
	opts Options

	width, height int
	tab           int
	menu          int

	viewport viewport.Model
	input    textinput.Model
	inputFor string
	editing  bool

	toast   string
	doctor  []string
	traffic []string
	devices []usbmux.Device
	history []history.Entry

	lastDown int64
	lastUp   int64
	lastTime time.Time
	downRate float64
	upRate   float64

	status   app.StatusView
	ticks    int
	quitting bool
}

type overviewItem struct {
	label string
	act   func(*Model) tea.Cmd
}

func (m *Model) mainItems() []overviewItem {
	proxy := m.opts.App.Proxy()
	onOff := func(on bool) string {
		if on {
			return "ON"
		}
		return "OFF"
	}
	return []overviewItem{
		{fmt.Sprintf("Ad/tracker blocking: %s", onOff(proxy.Blocking())), func(m *Model) tea.Cmd {
			on := !m.opts.App.Proxy().Blocking()
			m.opts.App.Proxy().SetBlocking(on)
			if err := m.opts.Config.SetAdBlock(on); err != nil {
				m.toast = "settings: " + err.Error()
			} else {
				m.toast = "ad blocking " + onOff(on)
			}
			return nil
		}},
		{fmt.Sprintf("Content rewriting: %s", onOff(proxy.Rewrite())), func(m *Model) tea.Cmd {
			on := !m.opts.App.Proxy().Rewrite()
			m.opts.App.Proxy().SetRewrite(on)
			if err := m.opts.Config.Update(func(c *config.Config) { c.Rewrite = on }); err != nil {
				m.toast = "settings: " + err.Error()
			} else {
				m.toast = "content rewriting " + onOff(on)
			}
			return nil
		}},
		{fmt.Sprintf("Image downscaling: %s", imageLabel(proxy.MaxImageDim())), func(m *Model) tea.Cmd {
			next := nextImageDim(proxy.MaxImageDim())
			m.opts.App.Proxy().SetMaxImageDim(next)
			if err := m.opts.Config.Update(func(c *config.Config) { c.MaxImage = next }); err != nil {
				m.toast = "settings: " + err.Error()
			} else {
				m.toast = "image downscaling: " + imageLabel(next)
			}
			return nil
		}},
		{"Sync clipboard", func(m *Model) tea.Cmd { m.startInput("clipboard"); return nil }},
		{"Show CA profile URL", func(m *Model) tea.Cmd { m.toast = m.opts.CAURL; return nil }},
		{"Uninstall TetherBack", func(m *Model) tea.Cmd { m.startInput("uninstall"); return nil }},
	}
}

func imageLabel(dim int) string {
	if dim <= 0 {
		return "OFF"
	}
	return fmt.Sprintf("%d px", dim)
}

func nextImageDim(current int) int {
	steps := []int{1600, 1024, 800, 0}
	for i, v := range steps {
		if v == current {
			return steps[(i+1)%len(steps)]
		}
	}
	return steps[0]
}

func New(opts Options) Model {
	if opts.HTTPPort == 0 {
		opts.HTTPPort = 8080
	}
	vp := viewport.New(80, 16)
	ti := textinput.New()
	ti.Placeholder = "https://example.com"
	return Model{opts: opts, viewport: vp, input: ti, lastTime: time.Now()}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(tickCmd(), m.refreshDevices(), m.runDoctor(), m.loadHistory())
}

func tickCmd() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		h := msg.Height - 8
		if h < 3 {
			h = 3
		}
		m.viewport.Width = msg.Width - 2
		m.viewport.Height = h
		m.refreshViewport()
		return m, nil
	case tickMsg:
		wasConnected := m.status.Connected
		m.status = m.opts.App.StatusView()
		now := time.Now()
		dt := now.Sub(m.lastTime).Seconds()
		if dt <= 0 {
			dt = 1
		}
		m.downRate = float64(m.status.BytesDown-m.lastDown) / dt
		m.upRate = float64(m.status.BytesUp-m.lastUp) / dt
		m.lastDown, m.lastUp, m.lastTime = m.status.BytesDown, m.status.BytesUp, now
		m.traffic = append(m.traffic, fmt.Sprintf("%s  ↓ %s/s  ↑ %s/s  streams=%d  blocked=%d",
			now.Format("15:04:05"), rate(m.downRate), rate(m.upRate), m.status.Streams, m.status.Blocked))
		if len(m.traffic) > 200 {
			m.traffic = m.traffic[len(m.traffic)-200:]
		}
		if m.tab == 2 {
			m.refreshViewport()
		}
		m.ticks++
		var cmds []tea.Cmd
		if wasConnected && !m.status.Connected {
			// The app writes the history entry as the session ends.
			cmds = append(cmds, tea.Tick(400*time.Millisecond, func(time.Time) tea.Msg {
				return historyReloadMsg{}
			}))
		}
		if m.tab == 4 && m.ticks%5 == 0 {
			cmds = append(cmds, m.loadHistory())
		}
		cmds = append(cmds, tickCmd())
		return m, tea.Batch(cmds...)
	case doctorMsg:
		m.doctor = msg.lines
		m.refreshViewport()
		return m, nil
	case actionMsg:
		m.toast = msg.text
		m.refreshViewport()
		return m, nil
	case devicesMsg:
		m.devices = msg.devices
		m.refreshViewport()
		return m, nil
	case historyMsg:
		changed := len(msg.entries) != len(m.history)
		if !changed && len(msg.entries) > 0 {
			changed = !msg.entries[0].Started.Equal(m.history[0].Started)
		}
		m.history = msg.entries
		m.refreshViewport()
		if changed {
			m.viewport.GotoTop()
		}
		return m, nil
	case historyReloadMsg:
		return m, m.loadHistory()
	case tea.KeyMsg:
		if m.editing {
			switch msg.String() {
			case "ctrl+c":
				m.quitting = true
				m.opts.App.Close()
				return m, tea.Quit
			case "esc":
				m.editing = false
				m.input.Blur()
				return m, nil
			case "enter":
				text := m.input.Value()
				kind := m.inputFor
				m.editing = false
				m.input.Blur()
				return m, m.sendInput(kind, text)
			}
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd
		}
		switch msg.String() {
		case "ctrl+c", "q":
			m.quitting = true
			m.opts.App.Close()
			return m, tea.Quit
		case "1", "2", "3", "4", "5":
			n := int(msg.String()[0] - '1')
			if n < len(tabs) {
				m.tab = n
				m.menu = 0
				m.refreshViewport()
				return m, m.refreshTab()
			}
		case "tab", "right":
			m.tab = (m.tab + 1) % len(tabs)
			m.menu = 0
			m.refreshViewport()
			return m, m.refreshTab()
		case "shift+tab", "left":
			m.tab = (m.tab - 1 + len(tabs)) % len(tabs)
			m.menu = 0
			m.refreshViewport()
			return m, m.refreshTab()
		case "up", "k":
			if m.menu > 0 {
				m.menu--
			}
		case "down", "j":
			if m.menu < len(m.currentItems())-1 {
				m.menu++
			}
		case "enter":
			items := m.currentItems()
			if m.menu >= 0 && m.menu < len(items) && items[m.menu].act != nil {
				return m, items[m.menu].act(&m)
			}
		case "c":
			if m.tab == 1 {
				m.startInput("report")
				return m, nil
			}
		case "r":
			switch m.tab {
			case 1:
				return m, m.runDoctor()
			case 3:
				return m, m.refreshDevices()
			case 4:
				return m, m.loadHistory()
			}
		case "pgup":
			m.viewport.ViewUp()
		case "pgdown":
			m.viewport.ViewDown()
		}
	}
	return m, nil
}

func (m *Model) currentItems() []overviewItem {
	switch m.tab {
	case 0:
		return m.mainItems()
	}
	return nil
}

func (m *Model) startInput(kind string) {
	m.editing = true
	m.inputFor = kind
	m.input.SetValue("")
	m.input.Focus()
	switch kind {
	case "uninstall":
		m.input.EchoMode = textinput.EchoPassword
		m.input.Placeholder = "device root SSH password (blank = alpine)"
	case "report":
		m.input.EchoMode = textinput.EchoPassword
		m.input.Placeholder = "device root SSH password (optional for device logs)"
	case "clipboard":
		m.input.EchoMode = textinput.EchoNormal
		m.input.Placeholder = "text for the device clipboard"
	default:
		m.input.EchoMode = textinput.EchoNormal
		m.input.Placeholder = ""
	}
}

func (m *Model) sendInput(kind, text string) tea.Cmd {
	dev := m.currentDevice()
	checks := append([]string(nil), m.doctor...)
	logf := m.opts.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return func() tea.Msg {
		switch kind {
		case "report":
			if m.opts.Report == nil {
				return actionMsg{"report: unavailable"}
			}
			logf("report requested")
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			text, err := m.opts.Report(ctx, dev, text, checks)
			if err != nil {
				return actionMsg{"report: " + err.Error()}
			}
			path, err := report.Save(text)
			if err != nil {
				logf("report save failed: %v", err)
				return actionMsg{"report save: " + err.Error()}
			}
			logf("report saved: %s", path)
			if err := report.Copy(text); err != nil {
				logf("report clipboard copy failed: %v", err)
				return actionMsg{"saved " + path + " (clipboard unavailable: " + err.Error() + ")"}
			}
			logf("report copied to clipboard")
			return actionMsg{"saved " + path + " and copied to clipboard"}
		case "uninstall":
			password := strings.TrimSpace(text)
			if password == "" {
				password = "alpine"
			}
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			if err := installer.Uninstall(ctx, installer.Options{UDID: dev.UDID, Password: password}); err != nil {
				logf("uninstall failed: %v", err)
				return actionMsg{"uninstall: " + err.Error()}
			}
			logf("uninstalled")
			return actionMsg{"uninstalled; respring may follow"}
		default:
			if strings.TrimSpace(text) == "" {
				return actionMsg{"nothing to send"}
			}
			payload := "clipboard\t" + base64.StdEncoding.EncodeToString([]byte(text))
			if err := m.opts.App.SendControl(payload); err != nil {
				return actionMsg{"send failed: " + err.Error()}
			}
			return actionMsg{"sent"}
		}
	}
}

// currentDevice prefers the live connection, then the device chosen at launch.
func (m *Model) currentDevice() usbmux.Device {
	if m.status.Device.UDID != "" {
		return m.status.Device
	}
	return m.opts.Device
}

func (m *Model) refreshViewport() {
	switch m.tab {
	case 1:
		m.viewport.SetContent(strings.Join(m.doctor, "\n"))
		m.viewport.GotoBottom()
	case 2:
		m.viewport.SetContent(strings.Join(m.traffic, "\n"))
		m.viewport.GotoBottom()
	case 3:
		var b strings.Builder
		for _, d := range m.devices {
			fmt.Fprintf(&b, "%d  %-18s %s\n", d.ID, d.Model(), d.UDID)
		}
		if b.Len() == 0 {
			b.WriteString("no USB devices")
		}
		m.viewport.SetContent(b.String())
	case 4:
		var b strings.Builder
		fmt.Fprintf(&b, "%-19s %-19s %-10s %-10s %-10s %-8s %s\n",
			"STARTED", "DEVICE", "DURATION", "DOWN", "UP", "BLOCKED", "ENDED")
		for _, e := range m.history {
			device := e.Device
			if device == "" {
				device = "unknown"
			}
			fmt.Fprintf(&b, "%-19s %-19s %-10s %-10s %-10s %-8d %s\n",
				e.Started.Local().Format("2006-01-02 15:04"),
				truncate(device, 19),
				formatDuration(e.DurationValue()),
				formatSize(e.BytesDown),
				formatSize(e.BytesUp),
				e.Blocked,
				e.Ended.Local().Format("15:04"))
		}
		if len(m.history) == 0 {
			b.WriteString("\nno sessions yet; connect a device to start the log")
		} else {
			b.WriteString("\nsession history is stored in ~/.tetherback/history.json")
		}
		m.viewport.SetContent(b.String())
	}
}

func (m *Model) refreshTab() tea.Cmd {
	switch m.tab {
	case 1:
		return m.runDoctor()
	case 3:
		return m.refreshDevices()
	case 4:
		return m.loadHistory()
	}
	return nil
}

func (m *Model) loadHistory() tea.Cmd {
	store := m.opts.History
	return func() tea.Msg {
		return historyMsg{entries: store.Entries()}
	}
}

func (m *Model) runDoctor() tea.Cmd {
	mux := m.opts.Mux
	want := m.currentDevice()
	httpPort := m.opts.HTTPPort
	return func() tea.Msg {
		var lines []string
		if mux == nil {
			return doctorMsg{[]string{failStyle.Render("[fail] usbmuxd: no client")}}
		}
		devs, err := mux.ListDevices()
		if err != nil {
			lines = append(lines, failStyle.Render("[fail] usbmuxd: "+err.Error()))
			return doctorMsg{lines}
		}
		lines = append(lines, okStyle.Render(fmt.Sprintf("[ ok ] usbmuxd: %d device(s)", len(devs))))
		dev, found := findDevice(devs, want)
		if !found {
			lines = append(lines, warnStyle.Render("[warn] device: not attached; waiting for reconnect"))
			return doctorMsg{lines}
		}
		lines = append(lines, okStyle.Render(fmt.Sprintf("[ ok ] device: %s (%s, id=%d)", dev.Model(), dev.UDID, dev.ID)))
		if conn, err := mux.Connect(dev.ID, 22); err != nil {
			lines = append(lines, warnStyle.Render("[warn] USB SSH: port 22 unavailable"))
		} else {
			conn.Close()
			lines = append(lines, okStyle.Render("[ ok ] USB SSH: port 22 reachable"))
		}
		if conn, err := mux.Connect(dev.ID, uint16(httpPort)); err != nil {
			lines = append(lines, failStyle.Render(fmt.Sprintf("[fail] proxy: port %d unavailable", httpPort)))
		} else {
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			fmt.Fprintf(conn, "GET http://tetherback.test/ HTTP/1.1\r\nHost: tetherback.test\r\nConnection: close\r\n\r\n")
			body, _ := io.ReadAll(io.LimitReader(conn, 32<<10))
			conn.Close()
			if strings.Contains(string(body), "200 OK") {
				lines = append(lines, okStyle.Render(fmt.Sprintf("[ ok ] proxy: HTTP through %d works", httpPort)))
			} else {
				lines = append(lines, failStyle.Render("[fail] proxy: unexpected response"))
			}
		}
		lines = append(lines, dimStyle.Render("[info] refreshed "+time.Now().Format("15:04:05")))
		return doctorMsg{lines}
	}
}

func findDevice(devs []usbmux.Device, want usbmux.Device) (usbmux.Device, bool) {
	for _, d := range devs {
		if want.UDID != "" && strings.EqualFold(d.UDID, want.UDID) {
			return d, true
		}
		if want.UDID == "" && want.ID != 0 && d.ID == want.ID {
			return d, true
		}
	}
	return usbmux.Device{}, false
}

func (m *Model) refreshDevices() tea.Cmd {
	mux := m.opts.Mux
	return func() tea.Msg {
		if mux == nil {
			return devicesMsg{}
		}
		devs, _ := mux.ListDevices()
		var usb []usbmux.Device
		for _, d := range devs {
			if d.IsUSB() {
				usb = append(usb, d)
			}
		}
		return devicesMsg{usb}
	}
}

func (m Model) View() string {
	if m.quitting {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s\n\n", titleStyle.Render("TETHERBACK"), m.headerText())
	for i, t := range tabs {
		if i == m.tab {
			b.WriteString(tabActive.Render(t))
		} else {
			b.WriteString(tabIdle.Render(t))
		}
		b.WriteString(" ")
	}
	b.WriteString("\n\n")
	if m.editing {
		b.WriteString(boxStyle.Render(m.input.View()))
		b.WriteString("\n\n")
	}
	switch m.tab {
	case 0:
		b.WriteString(m.mainView())
	case 1:
		b.WriteString(m.viewport.View())
	case 2:
		b.WriteString(m.viewport.View())
	case 3, 4:
		b.WriteString(m.viewport.View())
	}
	if m.toast != "" {
		b.WriteString("\n\n" + dimStyle.Render(m.toast))
	}
	help := "[1-5/tab/←→] tabs  [↑↓] select  [enter] activate  [q] quit"
	switch m.tab {
	case 1, 3, 4:
		help = "[1-5/tab/←→] tabs  [↑↓] scroll  [r] refresh  [q] quit"
		if m.tab == 1 {
			help = "[1-5/tab/←→] tabs  [↑↓] scroll  [r] refresh  [c] report  [q] quit"
		}
	}
	b.WriteString("\n\n" + dimStyle.Render(help))
	return b.String()
}

func (m Model) headerText() string {
	name := m.currentDevice().Model()
	if name == "" {
		name = "device"
	}
	prefix := fmt.Sprintf("TETHERBACK  %s", name)
	if !m.status.Connected {
		prefix = fmt.Sprintf("○ RECONNECTING  %s", name)
	}
	return fmt.Sprintf("%s  streams=%d  ↓ %s/s  ↑ %s/s",
		prefix, m.status.Streams, rate(m.downRate), rate(m.upRate))
}

func (m Model) mainView() string {
	st := m.status
	cards := lipgloss.JoinHorizontal(lipgloss.Top,
		boxStyle.Render(fmt.Sprintf("USB & PORTS\nProxy :8080  SOCKS :1080  DNS :53\nStreams: %d/256", st.Streams)),
		" ",
		boxStyle.Render(fmt.Sprintf("LIVE METRICS\n↓ %s/s   ↑ %s/s\nBlocked: %d", rate(m.downRate), rate(m.upRate), st.Blocked)),
	)
	var menu strings.Builder
	for i, item := range m.mainItems() {
		line := "  " + item.label
		if i == m.menu {
			line = cursor.Render("› ") + item.label
		}
		menu.WriteString(line + "\n")
	}
	return cards + "\n\n" + menu.String()
}

func formatSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.0f KB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	default:
		return fmt.Sprintf("%.2f GB", float64(n)/(1024*1024*1024))
	}
}

func formatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int64(d / time.Second)
	h := total / 3600
	m := (total % 3600) / 60
	sec := total % 60
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, sec)
	}
	return fmt.Sprintf("%02d:%02d", m, sec)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 1 {
		return s[:n]
	}
	return s[:n-1] + "…"
}

func rate(bps float64) string {
	if bps < 1024 {
		return fmt.Sprintf("%.0f B", bps)
	}
	if bps < 1024*1024 {
		return fmt.Sprintf("%.0f KB", bps/1024)
	}
	return fmt.Sprintf("%.1f MB", bps/(1024*1024))
}

// Run starts the alternate-screen dashboard and blocks until q/ctrl+c.
func Run(ctx context.Context, opts Options) error {
	m := New(opts)
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithContext(ctx))
	_, err := p.Run()
	return err
}
