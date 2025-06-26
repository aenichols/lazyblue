package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/bubbles/spinner"
)

type Device struct {
	Name       string
	Status     string
	Connected  bool
	InUse      bool
	InstanceId string
	Address    string
}

type model struct {
	devices []Device
	cursor  int
	err     error
	message string

	loading bool
	spinner spinner.Model
}

var (
	selectedStyle = lipgloss.NewStyle().
		Foreground(lipgloss.Color("0")).
		Background(lipgloss.Color("12")).
		Padding(0, 1)

	connectedStyle = lipgloss.NewStyle().
		Foreground(lipgloss.Color("10"))

	inUseStyle = lipgloss.NewStyle().
		Foreground(lipgloss.Color("14"))

	disconnectedStyle = lipgloss.NewStyle().
		Foreground(lipgloss.Color("9"))

	helpStyle = lipgloss.NewStyle().
		Foreground(lipgloss.Color("8")).
		Italic(true)

	statusBarStyle = lipgloss.NewStyle().
		Background(lipgloss.Color("8")).
		Foreground(lipgloss.Color("0")).
		Padding(0, 1).
		Align(lipgloss.Center)
)

func listBluetoothDevices() ([]Device, error) {
	psCmd := `
		$audioNames = Get-AudioDevice -List | Select-Object -ExpandProperty Name

		$props = Get-PnpDevice -Class Bluetooth | 
			Where-Object { 
				$_.FriendlyName -ne $null -and 
				$_.FriendlyName -notmatch 'Service Discovery|Avrcp Transport|Enumerator|RFCOMM|Bluetooth\(R\)' 
			} | ForEach-Object {
				$device = $_
				$isConnected = $false
				$address = ""

				# Match audio device name to Bluetooth FriendlyName (partial match)
				if ($audioNames | Where-Object { $_ -like "*$($device.FriendlyName)*" }) {
					$isConnected = $true
				}

				try {
					$devProps = Get-PnpDeviceProperty -InstanceId $device.InstanceId
					$addrMatch = $devProps | Where-Object { $_.KeyName -like '*A35996AB-11CF-4935-8B61-A6761081ECDF*12' }
					if ($addrMatch) {
						$address = $addrMatch.Data
					}
				} catch {}

				[PSCustomObject]@{
					Name = $device.FriendlyName
					Status = $device.Status
					Connected = $isConnected
					InstanceId = $device.InstanceId
					Address = $address
				}
			}

		$props | ConvertTo-Json -Depth 2
	`

	cmd := exec.Command("powershell.exe", "-Command", psCmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("PowerShell error:\n\n%s", out)
	}

	var devices []Device
	err = json.Unmarshal(out, &devices)
	if err != nil {
		return nil, fmt.Errorf("JSON parse error: %v\nOutput: %s", err, out)
	}

	return devices, nil
}

func toggleConnection(device Device) tea.Cmd {
	return func() tea.Msg {
		if device.Address == "" {
			return errMsg{fmt.Errorf("No Bluetooth address found for device: %s", device.Name)}
		}

		// Always release both profiles first to ensure a clean toggle
		_ = exec.Command("btcom", "-r", "-b", device.Address, "-s111e").Run()
		_ = exec.Command("btcom", "-r", "-b", device.Address, "-s110b").Run()

		var cmds []*exec.Cmd
		if device.Connected {
			// Disconnect both
			cmds = []*exec.Cmd{
				exec.Command("btcom", "-r", "-b", device.Address, "-s111e"),
				exec.Command("btcom", "-r", "-b", device.Address, "-s110b"),
			}
		} else {
			// Connect both
			cmds = []*exec.Cmd{
				exec.Command("btcom", "-c", "-b", device.Address, "-s111e"),
				exec.Command("btcom", "-c", "-b", device.Address, "-s110b"),
			}
		}

		for _, cmd := range cmds {
			out, err := cmd.CombinedOutput()
			if err != nil {
				output := strings.TrimSpace(string(out))
				return errMsg{fmt.Errorf("btcom error (%s):\n\n%s", cmd.Args[len(cmd.Args)-1], output)}
			}
		}

		return reloadMsg{}
	}
}

// Msgs
type deviceListMsg []Device
type errMsg struct{ error }
type tickMsg struct{}
type reloadMsg struct{}

func fetchDevices() tea.Cmd {
	return func() tea.Msg {
		devices, err := listBluetoothDevices()
		if err != nil {
			return errMsg{err}
		}
		return deviceListMsg(devices)
	}
}

func (m model) Init() tea.Cmd {
	return tea.Batch(
		m.spinner.Tick,
		fetchDevices(),
	)
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case deviceListMsg:
		m.devices = msg
		m.cursor = 0
		m.loading = false
		m.message = fmt.Sprintf("Found %d Bluetooth devices", len(msg))
		return m, nil

	case errMsg:
		m.err = msg
		m.loading = false
		return m, nil

	case reloadMsg:
		m.loading = true
		m.message = "Refreshing..."
		return m, tea.Batch(fetchDevices(), m.spinner.Tick)

	case tea.KeyMsg:
		switch msg.String() {
		case "q":
			return m, tea.Quit
		case "r":
			m.loading = true
			m.message = "Refreshing..."
			return m, tea.Batch(fetchDevices(), m.spinner.Tick)
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.cursor < len(m.devices)-1 {
				m.cursor++
			}
		case "enter":
			if len(m.devices) > 0 {
				selected := m.devices[m.cursor]
				m.message = fmt.Sprintf("%s %s [%s] via btcom...", 
					map[bool]string{true: "Disconnecting", false: "Connecting"}[selected.Connected],
					selected.Name,
					selected.Address,
				)
				m.loading = true
				return m, tea.Batch(toggleConnection(selected), m.spinner.Tick)
			}
		}
	}
	return m, nil
}

func (m model) View() string {
	if m.err != nil {
		return fmt.Sprintf("Error occurred\n\n%s", m.err)
	}

	if m.loading {
		msg := m.message
		if msg == "" {
			msg = "Loading Bluetooth devices..."
		}
		return fmt.Sprintf("%s %s\n", m.spinner.View(), msg)
	}

	var b strings.Builder
	b.WriteString("Discovered Bluetooth Devices\n\n")

	for i, d := range m.devices {
		icon := "❌"
		style := disconnectedStyle
		if d.Connected {
			icon = "✅"
			style = connectedStyle
		}
		label := fmt.Sprintf("%s %s [%s]", icon, d.Name, d.Address)

		if i == m.cursor {
			b.WriteString(selectedStyle.Render("• " + label) + "\n")
		} else {
			b.WriteString(style.Render("  " + label) + "\n")
		}
	}

	if m.message != "" {
		b.WriteString("\n")
		b.WriteString(statusBarStyle.Render(" " + m.message + " "))
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(helpStyle.Render("Use ↑(k)/↓(j) to navigate • Enter to connect/disconnect • r to refresh • q to quit"))
	b.WriteString("\n\n")

	// Dependencies display
	deps := "Dependencies required include Bluetooth Command Line Tools, PowerShell, and AudioDeviceCmdlets."
	depsStyle := lipgloss.NewStyle().
		Foreground(lipgloss.Color("8")).
		Italic(true).
		Align(lipgloss.Right)

	b.WriteString(depsStyle.Render(deps))
	b.WriteString("\n")

	return b.String()
}

func main() {
	spinnerModel := spinner.New()
	spinnerModel.Spinner = spinner.Points
	spinnerModel.Style = lipgloss.NewStyle().Foreground(lipgloss.Color("13"))
	m := model{spinner: spinnerModel, loading: true}

	p := tea.NewProgram(m)
	if err := p.Start(); err != nil {
		fmt.Println("App failed\n\n", err)
		os.Exit(1)
	}
}
