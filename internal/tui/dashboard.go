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

	"cablenet/internal/app"
	"cablenet/pkg/installer"
	"cablenet/pkg/usbmux"
)

type Options struct {
	App    *app.App
	Mux    *usbmux.Client
	Device usbmux.Device
	CAURL  string
}

type tickMsg time.Time
type doctorMsg struct{ lines []string }
type actionMsg struct{ text string }
type devicesMsg struct{ devices []usbmux.Device }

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

var tabs = []string{"Overview", "Doctor", "Traffic", "Tools", "Devices"}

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

	lastDown int64
	lastUp   int64
	lastTime time.Time
	downRate float64
	upRate   float64

	status   app.StatusView
	quitting bool
}

type overviewItem struct {
	label string
	act   func(*Model) tea.Cmd
}

func (m *Model) overviewItems() []overviewItem {
	blocking := m.opts.App.Proxy().Blocking()
	block := "OFF"
	if blocking {
		block = "ON"
	}
	return []overviewItem{
		{fmt.Sprintf("Ad/tracker blocking: %s", block), func(m *Model) tea.Cmd {
			m.opts.App.Proxy().SetBlocking(!m.opts.App.Proxy().Blocking())
			return nil
		}},
		{"Run doctor", func(m *Model) tea.Cmd { m.tab = 1; return m.runDoctor() }},
		{"Open URL on iPod…", func(m *Model) tea.Cmd { m.startInput("url"); return nil }},
		{"Sync clipboard…", func(m *Model) tea.Cmd { m.startInput("clipboard"); return nil }},
		{"Show CA profile URL", func(m *Model) tea.Cmd {
			m.toast = "Open in iPod Safari: " + m.opts.CAURL
			return nil
		}},
		{"Reinstall CableNet (CLI fallback)", func(m *Model) tea.Cmd {
			return m.act("reinstall")
		}},
		{"Uninstall CableNet", func(m *Model) tea.Cmd { return m.act("uninstall") }},
	}
}

func (m *Model) toolsItems() []overviewItem {
	return []overviewItem{
		{"Push URL to iPod", func(m *Model) tea.Cmd { m.startInput("url"); return nil }},
		{"Set iPod clipboard", func(m *Model) tea.Cmd { m.startInput("clipboard"); return nil }},
		{"CA profile URL", func(m *Model) tea.Cmd { m.toast = m.opts.CAURL; return nil }},
		{"Reinstall (run cablenet install in a shell)", func(m *Model) tea.Cmd { m.toast = "Run: cablenet install --ssh-password <pw>"; return nil }},
		{"Uninstall (uses USB SSH, alpine first)", func(m *Model) tea.Cmd { return m.act("uninstall") }},
	}
}

func New(opts Options) Model {
	vp := viewport.New(80, 16)
	ti := textinput.New()
	ti.Placeholder = "https://example.com"
	return Model{opts: opts, viewport: vp, input: ti, lastTime: time.Now()}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(tickCmd(), m.refreshDevices(), m.runDoctor())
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
		m.refreshViewport()
		return m, tickCmd()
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
	case tea.KeyMsg:
		if m.editing {
			switch msg.String() {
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
		case "tab", "right":
			m.tab = (m.tab + 1) % len(tabs)
			m.menu = 0
			m.refreshViewport()
			if m.tab == 1 {
				return m, m.runDoctor()
			}
			return m, m.refreshDevices()
		case "shift+tab", "left":
			m.tab = (m.tab - 1 + len(tabs)) % len(tabs)
			m.menu = 0
			m.refreshViewport()
			if m.tab == 1 {
				return m, m.runDoctor()
			}
			return m, m.refreshDevices()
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
		case "r":
			if m.tab == 1 {
				return m, m.runDoctor()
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
		return m.overviewItems()
	case 3:
		return m.toolsItems()
	}
	return nil
}

func (m *Model) startInput(kind string) {
	m.editing = true
	m.inputFor = kind
	m.input.SetValue("")
	m.input.Focus()
	if kind == "url" {
		m.input.Placeholder = "https://example.com"
	} else {
		m.input.Placeholder = "text for the iPod clipboard"
	}
}

func (m *Model) sendInput(kind, text string) tea.Cmd {
	return func() tea.Msg {
		if strings.TrimSpace(text) == "" {
			return actionMsg{"nothing to send"}
		}
		var payload string
		if kind == "url" {
			payload = "openurl\t" + base64.StdEncoding.EncodeToString([]byte(text))
		} else {
			payload = "clipboard\t" + base64.StdEncoding.EncodeToString([]byte(text))
		}
		if err := m.opts.App.SendControl(payload); err != nil {
			return actionMsg{"send failed: " + err.Error()}
		}
		return actionMsg{"sent"}
	}
}

func (m *Model) act(kind string) tea.Cmd {
	return func() tea.Msg {
		switch kind {
		case "uninstall":
			if err := installer.Uninstall(context.Background(), installer.Options{UDID: m.opts.Device.UDID, Password: "alpine"}); err != nil {
				return actionMsg{"uninstall: " + err.Error()}
			}
			return actionMsg{"uninstalled — respring may follow"}
		case "reinstall":
			deb, name := installer.EmbeddedDeb()
			_, err := installer.Install(context.Background(), installer.Options{
				UDID: m.opts.Device.UDID, Tier: "auto", Deb: deb, DebName: name, Yes: true, Password: "alpine",
			})
			if err != nil {
				return actionMsg{"reinstall: " + err.Error()}
			}
			return actionMsg{"reinstalled"}
		}
		return actionMsg{}
	}
}

func (m *Model) refreshViewport() {
	switch m.tab {
	case 1:
		m.viewport.SetContent(strings.Join(m.doctor, "\n"))
		m.viewport.GotoBottom()
	case 2:
		m.viewport.SetContent(strings.Join(m.traffic, "\n"))
		m.viewport.GotoBottom()
	case 4:
		var b strings.Builder
		for _, d := range m.devices {
			fmt.Fprintf(&b, "%d  %-18s %s\n", d.ID, d.Model(), d.UDID)
		}
		if b.Len() == 0 {
			b.WriteString("no USB devices")
		}
		m.viewport.SetContent(b.String())
	}
}

func (m *Model) runDoctor() tea.Cmd {
	mux := m.opts.Mux
	dev := m.opts.Device
	return func() tea.Msg {
		var lines []string
		if devs, err := mux.ListDevices(); err != nil {
			lines = append(lines, failStyle.Render("[fail] usbmuxd: "+err.Error()))
		} else {
			lines = append(lines, okStyle.Render(fmt.Sprintf("[ ok ] usbmuxd: %d device(s)", len(devs))))
		}
		if conn, err := mux.Connect(dev.ID, 22); err != nil {
			lines = append(lines, warnStyle.Render("[warn] USB SSH: port 22 unavailable"))
		} else {
			conn.Close()
			lines = append(lines, okStyle.Render("[ ok ] USB SSH: port 22 reachable"))
		}
		if info, err := installer.ReadLockdownInfo(mux, dev); err != nil {
			lines = append(lines, warnStyle.Render("[warn] lockdownd: "+err.Error()))
		} else {
			lines = append(lines, okStyle.Render(fmt.Sprintf("[ ok ] target: %s %s %s", info.ProductType, info.ProductVersion, info.CPUArchitecture)))
		}
		if conn, err := mux.Connect(dev.ID, 8080); err != nil {
			lines = append(lines, failStyle.Render("[fail] proxy: port 8080 unavailable"))
		} else {
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			fmt.Fprintf(conn, "GET http://cablenet.test/ HTTP/1.1\r\nHost: cablenet.test\r\nConnection: close\r\n\r\n")
			body, _ := io.ReadAll(io.LimitReader(conn, 32<<10))
			conn.Close()
			if strings.Contains(string(body), "200 OK") {
				lines = append(lines, okStyle.Render("[ ok ] proxy: HTTP through 8080 works"))
			} else {
				lines = append(lines, failStyle.Render("[fail] proxy: unexpected response"))
			}
		}
		return doctorMsg{lines}
	}
}

func (m *Model) refreshDevices() tea.Cmd {
	mux := m.opts.Mux
	return func() tea.Msg {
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
	fmt.Fprintf(&b, "%s  %s\n\n", titleStyle.Render("CABLENET"), m.headerText())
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
		b.WriteString(m.overviewView())
	case 1:
		b.WriteString(m.viewport.View())
	case 2:
		b.WriteString(m.viewport.View())
	case 3:
		b.WriteString(m.toolsView())
	case 4:
		b.WriteString(m.viewport.View())
	}
	if m.toast != "" {
		b.WriteString("\n\n" + dimStyle.Render(m.toast))
	}
	b.WriteString("\n\n" + dimStyle.Render("[tab/←→] tabs  [↑↓] select  [enter] activate  [r] doctor  [q] quit"))
	return b.String()
}

func (m Model) headerText() string {
	state := okStyle.Render("● ONLINE")
	if !m.status.Connected {
		state = warnStyle.Render("○ RECONNECTING")
	}
	return fmt.Sprintf("%s  %s  streams=%d  ↓ %s/s  ↑ %s/s",
		state, m.opts.Device.Model(), m.status.Streams, rate(m.downRate), rate(m.upRate))
}

func (m Model) overviewView() string {
	st := m.status
	cards := lipgloss.JoinHorizontal(lipgloss.Top,
		boxStyle.Render(fmt.Sprintf("USB & PORTS\nProxy :8080  SOCKS :1080  DNS :53\nStreams: %d/256  Blocked: %d", st.Streams, st.Blocked)),
		" ",
		boxStyle.Render(fmt.Sprintf("LIVE METRICS\n↓ %s/s   ↑ %s/s\nBlocked: %d", rate(m.downRate), rate(m.upRate), st.Blocked)),
	)
	var menu strings.Builder
	for i, item := range m.overviewItems() {
		line := "  " + item.label
		if i == m.menu {
			line = cursor.Render("› ") + item.label
		}
		menu.WriteString(line + "\n")
	}
	return cards + "\n\n" + menu.String() + "\n" + dimStyle.Render("CA profile: "+m.opts.CAURL)
}

func (m Model) toolsView() string {
	var menu strings.Builder
	for i, item := range m.toolsItems() {
		line := "  " + item.label
		if i == m.menu {
			line = cursor.Render("› ") + item.label
		}
		menu.WriteString(line + "\n")
	}
	return "TOOLS\n\n" + menu.String() + "\n" + dimStyle.Render("CA profile: "+m.opts.CAURL)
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
