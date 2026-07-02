package bot

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/provider"
	"github.com/omega-vps/protocol"
)

type TelegramBot struct {
	Bot          *tgbotapi.BotAPI
	Manager      *fleet.Manager
	Reg          *fleet.ConnRegistry
	Reviver      *provider.AutoReviver
	ChatIDs      []int64
}

func NewTelegramBot(token string, adminChatIDs string, manager *fleet.Manager, reg *fleet.ConnRegistry, reviver *provider.AutoReviver) (*TelegramBot, error) {
	bot, err := tgbotapi.NewBotAPI(token)
	if err != nil {
		return nil, fmt.Errorf("telegram auth: %w", err)
	}
	var chatIDs []int64
	for _, s := range strings.Split(adminChatIDs, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			log.Printf("[Bot] Skipping invalid chat ID %q: %v", s, err)
			continue
		}
		chatIDs = append(chatIDs, id)
	}
	if len(chatIDs) == 0 {
		return nil, fmt.Errorf("no valid admin chat IDs from: %q", adminChatIDs)
	}
	log.Printf("[Bot] Authorized as %s, %d admin(s)", bot.Self.UserName, len(chatIDs))
	return &TelegramBot{Bot: bot, Manager: manager, Reg: reg, Reviver: reviver, ChatIDs: chatIDs}, nil
}

func (t *TelegramBot) Start() {
	u := tgbotapi.NewUpdate(0)
	u.Timeout = 60
	updates := t.Bot.GetUpdatesChan(u)
	for update := range updates {
		if update.Message == nil || !update.Message.IsCommand() {
			continue
		}
		chatID := update.Message.Chat.ID
		args := strings.Fields(update.Message.Text)
		cmd := update.Message.Command()
		response := t.handleCommand(cmd, args)

		msg := tgbotapi.NewMessage(chatID, response)
		msg.ParseMode = "Markdown"
		if _, err := t.Bot.Send(msg); err != nil {
			log.Printf("[Bot] Send error: %v", err)
		}
	}
}

func (t *TelegramBot) handleCommand(cmd string, args []string) string {
	switch cmd {
	case "status":
		return t.cmdStatus()
	case "nodes":
		return t.cmdNodes(args)
	case "groups":
		return t.cmdGroups()
	case "optimize":
		return t.cmdOptimize(args)
	case "revive":
		return t.cmdRevive(args)
	case "shutdown":
		return t.cmdShutdown(args)
	case "exec":
		return t.cmdExec(args)
	case "traffic":
		return t.cmdTraffic()
	case "help":
		return t.cmdHelp()
	default:
		return "Unknown. Try /help"
	}
}

func (t *TelegramBot) cmdStatus() string {
	status := t.Manager.GetFleetStatus()
	connected := t.Reg.GetConnectedIDs()
	groups := t.Manager.GetGroups()

	var alive, crashed, overloaded, userSD, unknown int
	for _, s := range status {
		switch s {
		case fleet.StatusAlive:
			alive++
		case fleet.StatusCrashed:
			crashed++
		case fleet.StatusOverloaded:
			overloaded++
		case fleet.StatusUserShutdown:
			userSD++
		default:
			unknown++
		}
	}

	groupStr := ""
	for name, count := range groups {
		groupStr += fmt.Sprintf("  %s: %d\n", name, count)
	}

	return fmt.Sprintf(`*Fleet Status*
Total:     %d
Alive:     %d 🟢
Crashed:   %d 🔴
Overloaded %d 🟡
Shutdown:  %d ⚫
Unknown:   %d ⚪
Connected WS: %d

*Groups*
%s
Prov revival: %v
`, len(status), alive, crashed, overloaded, userSD, unknown, len(connected),
		groupStr, t.Reviver != nil && t.Reviver.HasProvider())
}

func (t *TelegramBot) cmdNodes(args []string) string {
	groupFilter := ""
	if len(args) > 1 {
		groupFilter = args[1]
	}

	all := t.Manager.ListNodes()
	if len(all) == 0 {
		return "No nodes registered."
	}

	var b strings.Builder
	if groupFilter != "" {
		b.WriteString(fmt.Sprintf("*Nodes (group: %s)*\n\n", groupFilter))
	} else {
		b.WriteString(fmt.Sprintf("*Nodes (%d total)*\n\n", len(all)))
	}

	for _, n := range all {
		if groupFilter != "" && n.Group != groupFilter {
			continue
		}
		icon := "🟢"
		switch n.Status {
		case fleet.StatusCrashed:
			icon = "🔴"
		case fleet.StatusOverloaded:
			icon = "🟡"
		case fleet.StatusUserShutdown:
			icon = "⚫"
		case fleet.StatusUnknown:
			icon = "⚪"
		}
		uptime := formatUptime(n.Uptime)
		b.WriteString(fmt.Sprintf("%s `%s` [%s] CPU:%.0f%% RAM:%.0f/%.0fMB Disk:%dGB Load:%.1f Up:%s Last:%s\n",
			icon, n.ID, n.Group, n.CPUUsage, n.RAMUsage, n.RAMTotal,
			n.DiskFree/1024, n.Load1, uptime, n.LastSeen.Format("15:04:05")))
	}
	return b.String()
}

func (t *TelegramBot) cmdGroups() string {
	groups := t.Manager.GetGroups()
	if len(groups) == 0 {
		return "No groups."
	}
	var b strings.Builder
	b.WriteString("*Groups*\n")
	for name, count := range groups {
		nodes := t.Manager.GetGroupNodes(name)
		b.WriteString(fmt.Sprintf("`%s`: %d nodes\n", name, count))
		for _, id := range nodes {
			n := t.Manager.GetNode(id)
			if n != nil {
				icon := "🟢"
				switch n.Status {
				case fleet.StatusCrashed:
					icon = "🔴"
				case fleet.StatusOverloaded:
					icon = "🟡"
				case fleet.StatusUserShutdown:
					icon = "⚫"
				}
				b.WriteString(fmt.Sprintf("  %s %s\n", icon, id))
			}
		}
	}
	return b.String()
}

func (t *TelegramBot) cmdOptimize(args []string) string {
	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("opt-%d", time.Now().Unix()),
		Action: "optimize",
	}

	if len(args) > 1 {
		// Group-specific
		group := args[1]
		nodes := t.Manager.GetGroupNodes(group)
		count := 0
		for _, id := range nodes {
			errCh := t.Reg.SendCommand(id, cmd)
			select {
			case err := <-errCh:
				if err == nil {
					count++
				}
			default:
			}
		}
		return fmt.Sprintf("Optimize sent to %d/%d nodes in group %s", count, len(nodes), group)
	}

	t.Reg.BroadcastCommand(cmd)
	return fmt.Sprintf("Optimize broadcast to all nodes (cmd=%s)", cmd.CmdID)
}

func (t *TelegramBot) cmdRevive(args []string) string {
	if len(args) < 2 {
		return "Usage: /revive <node_id> or /revive group:<group>"
	}

	target := args[1]
	if strings.HasPrefix(target, "group:") {
		group := strings.TrimPrefix(target, "group:")
		nodes := t.Manager.GetGroupNodes(group)
		if len(nodes) == 0 {
			return fmt.Sprintf("No nodes in group %s", group)
		}
		ok := 0
		for _, id := range nodes {
			if t.Reviver != nil {
				if err := t.Reviver.Revive(context.Background(), id); err != nil {
					log.Printf("[Revive] %s failed: %v", id, err)
				} else {
					ok++
				}
			}
		}
		return fmt.Sprintf("Revive sent to %d/%d nodes in %s", ok, len(nodes), group)
	}

	// Single node
	n := t.Manager.GetNode(target)
	if n == nil {
		return fmt.Sprintf("Node %s not found", target)
	}
	if t.Reviver != nil {
		if err := t.Reviver.Revive(context.Background(), target); err != nil {
			return fmt.Sprintf("Revive %s failed: %v", target, err)
		}
		return fmt.Sprintf("Revive signal sent to %s via %s API", target, "provider")
	}
	return fmt.Sprintf("Node %s found but no provider configured for auto-revival", target)
}

func (t *TelegramBot) cmdShutdown(args []string) string {
	if len(args) < 2 {
		return "Usage: /shutdown <node_id> or /shutdown group:<group>"
	}

	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("sd-%d", time.Now().Unix()),
		Action: "shutdown",
	}

	target := args[1]
	if strings.HasPrefix(target, "group:") {
		group := strings.TrimPrefix(target, "group:")
		nodes := t.Manager.GetGroupNodes(group)
		count := 0
		for _, id := range nodes {
			errCh := t.Reg.SendCommand(id, cmd)
			select {
			case err := <-errCh:
				if err == nil {
					count++
				}
			default:
			}
		}
		return fmt.Sprintf("Shutdown sent to %d/%d nodes in %s", count, len(nodes), group)
	}

	errCh := t.Reg.SendCommand(target, cmd)
	select {
	case err := <-errCh:
		if err != nil {
			return fmt.Sprintf("Shutdown %s failed: %v", target, err)
		}
	case <-time.After(3 * time.Second):
		return fmt.Sprintf("Timeout sending shutdown to %s", target)
	}
	return fmt.Sprintf("Shutdown sent to %s", target)
}

func (t *TelegramBot) cmdExec(args []string) string {
	if len(args) < 3 {
		return "Usage: /exec <node_id> <command>\nExample: /exec vps-nyc-01 'uptime'"
	}
	nodeID := args[1]
	command := strings.Join(args[2:], " ")

	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("exec-%d", time.Now().Unix()),
		Action: "exec",
		Params: map[string]string{"cmd": command},
	}

	errCh := t.Reg.SendCommand(nodeID, cmd)
	select {
	case err := <-errCh:
		if err != nil {
			return fmt.Sprintf("Exec on %s failed: %v", nodeID, err)
		}
	case <-time.After(5 * time.Second):
		return fmt.Sprintf("Timeout on %s", nodeID)
	}
	return fmt.Sprintf("Exec sent to %s. Result will appear in logs (future: async reply)", nodeID)
}

func (t *TelegramBot) cmdTraffic() string {
	traffic := t.Manager.GetTraffic()
	if len(traffic) == 0 {
		return "No traffic data yet."
	}
	// Latest per node
	seen := make(map[string]fleet.TrafficSummary)
	for _, tr := range traffic {
		seen[tr.NodeID] = tr
	}

	var b strings.Builder
	b.WriteString("*Traffic (last sample)*\n")
	for id, tr := range seen {
		b.WriteString(fmt.Sprintf("`%s`  ↑%s/s  ↓%s/s\n",
			id, formatBytes(uint64(tr.SentRate)), formatBytes(uint64(tr.RecvRate))))
	}
	return b.String()
}

func (t *TelegramBot) cmdHelp() string {
	return `*OmegaVPS Commands*

/status           — Fleet summary
/nodes [group]    — Detailed node list (optional group filter)
/groups           — List groups with members
/optimize [group] — Auto-compact all nodes (or group)
/revive <id|group:g> — Reboot via provider API
/shutdown <id|group:g> — Remote shutdown
/exec <id> <cmd>  — Run command on node
/traffic          — Traffic rates per node
/help             — This message`
}

func (t *TelegramBot) SendMessage(text string) {
	for _, chatID := range t.ChatIDs {
		msg := tgbotapi.NewMessage(chatID, text)
		msg.ParseMode = "Markdown"
		if _, err := t.Bot.Send(msg); err != nil {
			log.Printf("[Bot] Send to %d failed: %v", chatID, err)
		}
	}
}

func (t *TelegramBot) SendAlert(nodeID, status string) {
	text := fmt.Sprintf("🚨 *ALERT:* Node %s is *%s*!", nodeID, status)
	for _, chatID := range t.ChatIDs {
		msg := tgbotapi.NewMessage(chatID, text)
		msg.ParseMode = "Markdown"
		if _, err := t.Bot.Send(msg); err != nil {
			log.Printf("[Bot] Alert send to %d failed: %v", chatID, err)
		}
	}
}

func formatUptime(s uint64) string {
	if s == 0 {
		return "-"
	}
	d := s / 86400
	s %= 86400
	h := s / 3600
	s %= 3600
	m := s / 60
	return fmt.Sprintf("%dd%dh%dm", d, h, m)
}

func formatBytes(b uint64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1fGB", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1fKB", float64(b)/(1<<10))
	default:
		return fmt.Sprintf("%dB", b)
	}
}
