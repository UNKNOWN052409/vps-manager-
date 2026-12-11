package bot

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/omega-vps/nexus/internal/controller"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/provider"
	"github.com/omega-vps/protocol"
)

// ── Exec Command Whitelist ──
// Only commands in this whitelist can be executed via /exec.
// This prevents arbitrary command execution through the Telegram bot.
// Configure via EXEC_WHITELIST env var (comma-separated, e.g., "uptime,df -h,free -m").
// Default whitelist contains read-only diagnostic commands.

var defaultExecWhitelist = []string{
	"uptime",
	"df -h",
	"free -m",
	"ps aux",
	"ps aux --sort=-%mem | head -20",
	"top -b -n1 | head -30",
	"netstat -tlnp",
	"ss -tlnp",
	"ip addr",
	"hostname",
	"uname -a",
	"cat /etc/os-release",
	"systemctl status --no-pager",
	"docker ps",
	"docker stats --no-stream",
	"ls -la",
	"pwd",
	"date",
	"whoami",
	"id",
	"cat /proc/loadavg",
	"cat /proc/meminfo",
	"cat /proc/cpuinfo | head -20",
	"ip route",
	"ping -c 3 1.1.1.1",
	"curl -sI https://example.com",
}

func parseExecWhitelist() []string {
	env := os.Getenv("EXEC_WHITELIST")
	if env == "" {
		return defaultExecWhitelist
	}
	if env == "*" {
		return nil // nil means allow all
	}
	list := strings.Split(env, ",")
	for i := range list {
		list[i] = strings.TrimSpace(list[i])
	}
	return list
}

type TelegramBot struct {
	Bot           *tgbotapi.BotAPI
	Manager       *fleet.Manager
	Reg           *fleet.ConnRegistry
	Reviver       *provider.AutoReviver
	Reconciler    *controller.Reconciler
	AutoScaler    *controller.AutoScaler
	RolloutCtrl   *controller.RolloutController
	WLMgr         WorkloadManager
	ChatIDs       []int64
	ExecWhitelist []string // allowed commands for /exec; nil = allow all
}

// WorkloadManager interface — implemented by workload.Manager
type WorkloadManager interface {
	ListWorkloads() []protocol.WorkloadSpec
	DeployWorkload(nodeID string, wType protocol.WorkloadType, account string, creds map[string]string, gpuIndex int, resources map[string]string) (*protocol.WorkloadSpec, error)
	RemoveWorkload(workloadID string) error
	PickBestNode(gpuRequired, cpuOnly bool, requiredFiles []string) string
}

func NewTelegramBot(token string, adminChatIDs string, manager *fleet.Manager, reg *fleet.ConnRegistry, reviver *provider.AutoReviver,
	reconciler *controller.Reconciler, autoscaler *controller.AutoScaler, rolloutCtrl *controller.RolloutController) (*TelegramBot, error) {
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
			slog.Warn("[Bot] Skipping invalid chat ID:", "arg", s, "err", err)
			continue
		}
		chatIDs = append(chatIDs, id)
	}
	if len(chatIDs) == 0 {
		return nil, fmt.Errorf("no valid admin chat IDs from: %q", adminChatIDs)
	}
	slog.Info("[Bot] Authorized as admin(s)", "name", bot.Self.UserName, "count", len(chatIDs))

	execWhitelist := parseExecWhitelist()
	if execWhitelist == nil {
		slog.Info("[Bot] Exec whitelist: ALL commands allowed (EXEC_WHITELIST=*)")
	} else {
		slog.Info("[Bot] Exec whitelist: commands", "count", len(execWhitelist))
	}

	return &TelegramBot{Bot: bot, Manager: manager, Reg: reg, Reviver: reviver,
		Reconciler: reconciler, AutoScaler: autoscaler, RolloutCtrl: rolloutCtrl,
		ChatIDs: chatIDs, ExecWhitelist: execWhitelist}, nil
}

func (t *TelegramBot) Start() {
	u := tgbotapi.NewUpdate(0)
	u.Timeout = 60 // long-poll timeout in seconds (Telegram API default)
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
			slog.Warn("[Bot] Send error:", "err", err)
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
	// Phase 2: K8s-style commands
	case "scale":
		return t.cmdScale(args)
	case "autoscale":
		return t.cmdAutoscale(args)
	case "apply":
		return t.cmdApply(args)
	case "rollout":
		return t.cmdRollout(args)
	case "rollback":
		return t.cmdRollback(args)
	case "describe":
		return t.cmdDescribe(args)
	case "offer":
		return t.cmdOffer(args)
	case "reservoir":
		return t.cmdReservoir()
	case "trace":
		return t.cmdTrace(args)
	case "execwhitelist":
		return t.cmdExecWhitelist(args)
	case "workloads":
		return t.cmdWorkloads()
	case "workload":
		if len(args) < 2 {
			return "Usage: `/workload add|remove ...`"
		}
		switch args[1] {
		case "add":
			return t.cmdWorkloadAdd(args)
		case "remove":
			return t.cmdWorkloadRemove(args)
		default:
			return "Unknown workload subcommand. Use: add, remove"
		}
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
	for name := range groups {
		desired := t.Manager.GetDesiredReplicas(name)
		aliveInGroup := t.Manager.CountAliveInGroup(name)
		groupStr += fmt.Sprintf("  %s: %d alive / %d desired\n", name, aliveInGroup, desired)
	}

	// Show controller stats
	rcStats := ""
	if t.Reconciler != nil {
		rcStats = fmt.Sprintf("\n*Controller*\nReconciliations: %d\nRevives: %d\nShutdowns: %d\n",
			t.Reconciler.TotalReconciliations, t.Reconciler.TotalRevives, t.Reconciler.TotalShutdowns)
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
Prov create: %v%s
`, len(status), alive, crashed, overloaded, userSD, unknown, len(connected),
		groupStr,
		t.Reviver != nil && t.Reviver.HasProvider(),
		t.Reviver != nil && t.Reviver.CanCreate(),
		rcStats)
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
		desired := t.Manager.GetDesiredReplicas(name)
		aliveInGroup := t.Manager.CountAliveInGroup(name)
		gs := t.Manager.GetGroupState(name)
		status := ""
		if gs != nil {
			if gs.Autoscale {
				status = fmt.Sprintf(" (autoscale=%v min=%d max=%d cpu=%.0f%% ram=%.0f%%)",
					gs.Autoscale, gs.MinReplicas, gs.MaxReplicas, gs.TargetCPU, gs.TargetRAM)
			}
		}
		b.WriteString(fmt.Sprintf("`%s`: %d nodes | %d alive / %d desired%s\n", name, count, aliveInGroup, desired, status))
		nodes := t.Manager.GetGroupNodes(name)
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
					slog.Warn("[Revive] failed:", "id", id, "err", err)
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

	// Check exec whitelist
	if t.ExecWhitelist != nil {
		allowed := false
		for _, allowedCmd := range t.ExecWhitelist {
			if command == allowedCmd {
				allowed = true
				break
			}
		}
		if !allowed {
			slog.Warn("[Bot] BLOCKED exec from: (not in whitelist)", "id", nodeID, "arg", command)
			return fmt.Sprintf("❌ Command not allowed. Only whitelisted commands are accepted.\nUse `EXEC_WHITELIST=*` env to allow all, or add your command to the list.\nRun /execwhitelist to see permitted commands.")
		}
	}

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

// cmdExecWhitelist shows the current exec command whitelist.
func (t *TelegramBot) cmdExecWhitelist(args []string) string {
	if t.ExecWhitelist == nil {
		return "All commands are allowed (EXEC_WHITELIST=*). No restrictions."
	}
	if len(t.ExecWhitelist) == 0 {
		return "No commands in whitelist — all /exec commands will be blocked."
	}
	var b strings.Builder
	b.WriteString("*Allowed /exec Commands*\n\n")
	for _, cmd := range t.ExecWhitelist {
		b.WriteString(fmt.Sprintf("  `%s`\n", cmd))
	}
	b.WriteString("\n_Set EXEC_WHITELIST=* to allow all, or add commands as a comma-separated list._")
	return b.String()
}

func (t *TelegramBot) cmdTraffic() string {
	traffic := t.Manager.GetTraffic()
	if len(traffic) == 0 {
		return "No traffic data yet."
	}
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

// ── Phase 2: K8s-style Commands ──

// cmdScale implements `/scale <group> <replicas>` — set desired replicas.
// Equivalent to `kubectl scale deployment/<group> --replicas=N`
func (t *TelegramBot) cmdScale(args []string) string {
	if len(args) < 2 {
		groups := t.Manager.GetAllGroupStates()
		var b strings.Builder
		b.WriteString("*Desired Replicas*\n")
		for name, gs := range groups {
			alive := t.Manager.CountAliveInGroup(name)
			b.WriteString(fmt.Sprintf("`%s`: %d alive, %d desired%s\n",
				name, alive, gs.DesiredReplicas, func() string {
					if gs.Autoscale {
						return fmt.Sprintf(" (autoscale: %d-%d)", gs.MinReplicas, gs.MaxReplicas)
					}
					return ""
				}()))
		}
		return b.String()
	}

	group := args[1]
	replicas := 0
	if len(args) >= 3 {
		var err error
		replicas, err = strconv.Atoi(args[2])
		if err != nil {
			return "Usage: /scale <group> <replicas>\nExample: /scale web 10"
		}
	}

	if replicas > 0 {
		if err := t.Manager.SetDesiredReplicas(group, replicas); err != nil {
			return fmt.Sprintf("Failed to set desired replicas: %v", err)
		}
	}

	desired := t.Manager.GetDesiredReplicas(group)
	alive := t.Manager.CountAliveInGroup(group)
	gs := t.Manager.GetGroupState(group)

	status := ""
	if gs != nil && gs.Autoscale {
		status = fmt.Sprintf(" (autoscale enabled, range: %d-%d)", gs.MinReplicas, gs.MaxReplicas)
	}
	return fmt.Sprintf("Group `%s`: %d alive / %d desired%s\n_Controller will reconcile..._",
		group, alive, desired, status)
}

// cmdAutoscale implements `/autoscale <group> <min> <max> <cpu%> <ram%>`
// Equivalent to `kubectl autoscale deployment/<group> --min=3 --max=20 --cpu-percent=70`
func (t *TelegramBot) cmdAutoscale(args []string) string {
	if len(args) < 2 {
		return "Usage: `/autoscale <group> <min> <max> <cpu_target%> <ram_target%>`\n" +
			"Example: `/autoscale web 3 20 70 80`\n" +
			"Use `/autoscale <group> off` to disable autoscaling"
	}

	group := args[1]

	if len(args) == 2 || (len(args) >= 3 && args[2] == "off") {
		// Disable autoscaling
		if err := t.Manager.ConfigureAutoscale(group, false, 1, 100, 80, 85); err != nil {
			return fmt.Sprintf("Failed to disable autoscale: %v", err)
		}
		return fmt.Sprintf("Autoscaling disabled for group `%s`", group)
	}

	if len(args) < 5 {
		return "Usage: `/autoscale <group> <min> <max> <cpu_target%> <ram_target%>`"
	}

	minR, _ := strconv.Atoi(args[2])
	maxR, _ := strconv.Atoi(args[3])
	cpuTarget, _ := strconv.ParseFloat(args[4], 64)
	ramTarget := 85.0
	if len(args) >= 6 {
		ramTarget, _ = strconv.ParseFloat(args[5], 64)
	}

	if minR <= 0 {
		minR = 1
	}
	if maxR <= minR {
		maxR = minR + 10
	}
	if cpuTarget <= 0 {
		cpuTarget = 80
	}
	if ramTarget <= 0 {
		ramTarget = 85
	}

	if err := t.Manager.ConfigureAutoscale(group, true, minR, maxR, cpuTarget, ramTarget); err != nil {
		return fmt.Sprintf("Failed to configure autoscale: %v", err)
	}

	return fmt.Sprintf("Autoscale configured for `%s`: min=%d max=%d cpu=%.0f%% ram=%.0f%%\n_Controller will handle scaling._",
		group, minR, maxR, cpuTarget, ramTarget)
}

// cmdApply implements `/apply` — apply a declarative fleet spec.
// Accepts the YAML/JSON spec as a code block in the message.
// Equivalent to `kubectl apply -f deployment.yaml`
func (t *TelegramBot) cmdApply(args []string) string {
	return "To apply a fleet spec, send a YAML/JSON code block:\n" +
		"```\napiVersion: omegavps.io/v1\nkind: Fleet\nmetadata:\n  name: production-web\nspec:\n  replicas: 5\n  group: web\n  services:\n    - name: web\n      port: 8080\n  autoscale:\n    minReplicas: 3\n    maxReplicas: 20\n    targetCPU: 70\n```\n" +
		"_Use /scale, /autoscale, and /rollout commands._"
}

// cmdRollout implements rollout commands for rolling updates.
// Equivalent to `kubectl rollout`
func (t *TelegramBot) cmdRollout(args []string) string {
	if len(args) < 2 {
		return "Usage:\n" +
			"  `/rollout status <group>` — check rollout status\n" +
			"  `/rollout start <group> <version>` — start rolling update\n" +
			"  `/rollback <group>` — rollback to previous version"
	}

	sub := args[1]
	switch sub {
	case "status":
		if len(args) < 3 {
			return "Usage: /rollout status <group>"
		}
		group := args[2]
		if t.RolloutCtrl == nil {
			return "Rollout controller not initialized"
		}
		return fmt.Sprintf("Rollout status for `%s`: %s", group, t.RolloutCtrl.RolloutStatus(group))

	case "start":
		if len(args) < 3 {
			return "Usage: /rollout start <group> <version>\nExample: /rollout start web v2"
		}
		group := args[2]
		version := "latest"
		if len(args) >= 4 {
			version = args[3]
		}
		if t.RolloutCtrl == nil {
			return "Rollout controller not initialized"
		}
		go func() {
			if err := t.RolloutCtrl.StartRollout(group, version, 2, nil, nil); err != nil {
				slog.Warn("[Bot] Rollout error:", "err", err)
				t.SendMessage(fmt.Sprintf("❌ Rollout for `%s` failed: %v", group, err))
			} else {
				t.SendMessage(fmt.Sprintf("✅ Rollout for `%s` (version=%s) completed!", group, version))
			}
		}()
		return fmt.Sprintf("🚀 Rollout started for `%s` (version=%s). Check /rollout status %s", group, version, group)

	default:
		return "Unknown rollout subcommand. Use: status, start"
	}
}

// cmdRollback implements `/rollback <group>` — rollback a rollout.
func (t *TelegramBot) cmdRollback(args []string) string {
	if len(args) < 2 {
		return "Usage: /rollback <group>"
	}
	group := args[1]
	if t.RolloutCtrl == nil {
		return "Rollout controller not initialized"
	}
	if err := t.RolloutCtrl.Rollback(group); err != nil {
		return fmt.Sprintf("Rollback failed: %v", err)
	}
	return fmt.Sprintf("🔄 Rollback initiated for `%s`", group)
}

// cmdDescribe shows detailed status for a group (like `kubectl describe`).
func (t *TelegramBot) cmdDescribe(args []string) string {
	if len(args) < 2 {
		return "Usage: /describe <group>\nExample: /describe web"
	}

	group := args[1]
	gs := t.Manager.GetGroupState(group)
	nodes := t.Manager.ListNodesInGroup(group)
	aliveCount := t.Manager.CountAliveInGroup(group)
	crashedCount := t.Manager.CountCrashedInGroup(group)
	avgCPU, avgRAM, _ := t.Manager.GetGroupMetrics(group)
	metrics := t.Manager.GetRecentMetrics(group, 5)

	var b strings.Builder
	b.WriteString(fmt.Sprintf("*Group: %s*\n\n", group))

	if gs != nil {
		b.WriteString(fmt.Sprintf("*Desired State*\n"))
		b.WriteString(fmt.Sprintf("  Replicas: %d\n", gs.DesiredReplicas))
		b.WriteString(fmt.Sprintf("  Autoscale: %v\n", gs.Autoscale))
		if gs.Autoscale {
			b.WriteString(fmt.Sprintf("  Min: %d, Max: %d\n", gs.MinReplicas, gs.MaxReplicas))
			b.WriteString(fmt.Sprintf("  Target CPU: %.0f%%, Target RAM: %.0f%%\n", gs.TargetCPU, gs.TargetRAM))
		}
		if gs.RolloutStatus != "" {
			b.WriteString(fmt.Sprintf("  Rollout: version=%s status=%s\n", gs.RolloutVersion, gs.RolloutStatus))
		}
		b.WriteString("\n")
	}

	b.WriteString(fmt.Sprintf("*Actual State*\n"))
	b.WriteString(fmt.Sprintf("  Alive: %d\n", aliveCount))
	b.WriteString(fmt.Sprintf("  Crashed: %d\n", crashedCount))
	b.WriteString(fmt.Sprintf("  Avg CPU: %.1f%%\n", avgCPU))
	b.WriteString(fmt.Sprintf("  Avg RAM: %.1f%%\n", avgRAM))
	b.WriteString(fmt.Sprintf("  Total nodes: %d\n\n", len(nodes)))

	if len(metrics) > 0 {
		b.WriteString("*Recent Metrics*\n")
		for _, m := range metrics {
			b.WriteString(fmt.Sprintf("  CPU:%.1f%% RAM:%.1f%% Alive:%d (%s)\n",
				m.AvgCPU, m.AvgRAM, m.AliveCount, m.Timestamp.Format("15:04:05")))
		}
		b.WriteString("\n")
	}

	b.WriteString("*Nodes*\n")
	for _, n := range nodes {
		icon := "🟢"
		switch n.Status {
		case fleet.StatusCrashed:
			icon = "🔴"
		case fleet.StatusOverloaded:
			icon = "🟡"
		case fleet.StatusUserShutdown:
			icon = "⚫"
		}
		uptime := formatUptime(n.Uptime)
		b.WriteString(fmt.Sprintf("  %s `%s` CPU:%.0f%% RAM:%.0f/%.0fMB Load:%.1f Up:%s\n",
			icon, n.ID, n.CPUUsage, n.RAMUsage, n.RAMTotal, n.Load1, uptime))
	}

	return b.String()
}

// ── Mesh Commands (Resource Pooling) ──

// cmdOffer sets a node's resource offering type.
// Usage: /offer <node_id> <type>
// Types: full, cpu, gpu, bandwidth, storage
func (t *TelegramBot) cmdOffer(args []string) string {
	if len(args) < 3 {
		return "Usage: `/offer <node_id> <type>`\n" +
			"Types: `full`, `cpu`, `gpu`, `bandwidth`, `storage`\n" +
			"Example: `/offer node-nyc-01 gpu`"
	}

	nodeID := args[1]
	offeringType := fleet.OfferingType(args[2])

	switch offeringType {
	case fleet.OfferingFull, fleet.OfferingCPU, fleet.OfferingGPU,
		fleet.OfferingBandwidth, fleet.OfferingStorage:
		// valid
	default:
		return fmt.Sprintf("Invalid offering type: %s. Use: full, cpu, gpu, bandwidth, storage", args[2])
	}

	t.Manager.SetOffering(nodeID, fleet.Offering{Type: offeringType})
	return fmt.Sprintf("✅ Node `%s` now declared as `%s` offering", nodeID, offeringType)
}

// cmdReservoir shows the aggregated resource pool across all nodes.
func (t *TelegramBot) cmdReservoir() string {
	r := t.Manager.GetReservoir()

	var b strings.Builder
	b.WriteString("*Mesh Reservoir* — Combined Resources\n\n")

	b.WriteString(fmt.Sprintf("CPU:     %.0f cores\n", r.TotalCPUCores))
	b.WriteString(fmt.Sprintf("RAM:     %.1f GB\n", r.TotalRAMGB))
	b.WriteString(fmt.Sprintf("Disk:    %d GB\n", r.TotalDiskGB))
	b.WriteString(fmt.Sprintf("GPU:     %d (%v)\n", r.TotalGPUs, r.GPUModels))
	b.WriteString(fmt.Sprintf("BW:      %d GB/mo\n", r.TotalBWGB))
	b.WriteString("\n")

	b.WriteString(fmt.Sprintf("Nodes:   %d total, %d alive, %d crashed\n", r.TotalNodes, r.AliveNodes, r.CrashedNodes))
	b.WriteString(fmt.Sprintf("  Full:      %d\n", r.FullNodes))
	b.WriteString(fmt.Sprintf("  CPU-only:  %d\n", r.CPUNodes))
	b.WriteString(fmt.Sprintf("  GPU-only:  %d\n", r.GPUNodes))
	b.WriteString(fmt.Sprintf("  BW-only:   %d\n", r.BWNodes))
	b.WriteString(fmt.Sprintf("  Storage:   %d\n", r.StorageNodes))

	return b.String()
}

// cmdTrace runs diagnosis on a node.
// Shows offering, health history, connectivity, and suggested fixes.
func (t *TelegramBot) cmdTrace(args []string) string {
	if len(args) < 2 {
		return "Usage: /trace <node_id>\nExample: /trace node-nyc-01"
	}

	nodeID := args[1]
	n := t.Manager.GetNode(nodeID)
	if n == nil {
		return fmt.Sprintf("Node `%s` not found", nodeID)
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("*Trace: %s*\n\n", nodeID))

	b.WriteString("*Status*\n")
	icon := "🟢"
	switch n.Status {
	case fleet.StatusCrashed:
		icon = "🔴"
	case fleet.StatusOverloaded:
		icon = "🟡"
	case fleet.StatusUserShutdown:
		icon = "⚫"
	}
	b.WriteString(fmt.Sprintf("  Status: %s %s\n", icon, n.Status))
	b.WriteString(fmt.Sprintf("  CPU:    %.0f%%\n", n.CPUUsage))
	b.WriteString(fmt.Sprintf("  RAM:    %.0f/%.0f MB\n", n.RAMUsage, n.RAMTotal))
	b.WriteString(fmt.Sprintf("  Disk:   %d/%d MB free\n", n.DiskFree, n.DiskTotal))
	b.WriteString(fmt.Sprintf("  Load:   %.1f / %.1f\n", n.Load1, n.Load5))
	b.WriteString(fmt.Sprintf("  Uptime: %s\n", formatUptime(n.Uptime)))
	b.WriteString(fmt.Sprintf("  Last:   %s\n", n.LastSeen.Format("15:04:05 UTC")))
	b.WriteString("\n")

	b.WriteString("*Offering*\n")
	o := t.Manager.GetOffering(nodeID)
	if o != nil {
		b.WriteString(fmt.Sprintf("  Type: %s\n", o.Type))
		if o.CPUCores > 0 {
			b.WriteString(fmt.Sprintf("  CPU:  %d cores @ %.1f GHz\n", o.CPUCores, o.CPUGHz))
		}
		if o.GPUs > 0 {
			b.WriteString(fmt.Sprintf("  GPU:  %d × %s (%.0f GB VRAM)\n", o.GPUs, o.GPUModel, o.VRAMGB))
		}
		if o.BWGB > 0 {
			b.WriteString(fmt.Sprintf("  BW:   %d GB/mo\n", o.BWGB))
		}
		if o.DiskGB > 0 {
			b.WriteString(fmt.Sprintf("  Disk: %d GB\n", o.DiskGB))
		}
	} else {
		b.WriteString("  No offering declared. Use `/offer <id> <type>` to set.\n")
	}
	b.WriteString("\n")

	// Diagnosis / suggested fixes
	b.WriteString("*Diagnosis*\n")
	var issues []string
	if n.Status == fleet.StatusCrashed {
		issues = append(issues, "❌ Node is CRASHED — try `/revive "+nodeID+"` to reboot")
	}
	if n.CPUUsage > 80 {
		issues = append(issues, "⚠️  High CPU ("+fmt.Sprintf("%.0f", n.CPUUsage)+"%) — consider `/optimize` or upgrading")
	}
	if n.RAMTotal > 0 && (n.RAMUsage/n.RAMTotal)*100 > 85 {
		issues = append(issues, "⚠️  High RAM usage — run `/optimize "+nodeID+"` to compact")
	}
	if n.DiskFree < 512 {
		issues = append(issues, "⚠️  Low disk space (<512MB free) — clean up or add storage")
	}
	if n.DiskTotal > 0 && float64(n.DiskFree)/float64(n.DiskTotal)*100 < 10 {
		issues = append(issues, "⚠️  Disk almost full (<10% free)")
	}
	traffic := t.Manager.GetTrafficByNode(nodeID)
	if traffic != nil && (traffic.SentRate > 50*1024*1024 || traffic.RecvRate > 50*1024*1024) {
		issues = append(issues, "📶  High network traffic (>50 MB/s)")
	}

	if len(issues) == 0 {
		b.WriteString("  ✅ No issues detected\n")
	} else {
		for _, issue := range issues {
			b.WriteString("  " + issue + "\n")
		}
	}

	return b.String()
}

func (t *TelegramBot) cmdWorkloads() string {
	if t.WLMgr == nil {
		return "Workload manager not initialized"
	}
	wls := t.WLMgr.ListWorkloads()
	if len(wls) == 0 {
		return "No workloads deployed. Use `/workload add`"
	}
	var b strings.Builder
	b.WriteString("*Workloads (Multi-Instance CLI)*\n\n")
	for _, w := range wls {
		if w.Status == protocol.WorkloadRemoved {
			continue
		}
		statusEmoji := map[protocol.WorkloadStatus]string{
			protocol.WorkloadDeploying: "🔄",
			protocol.WorkloadRunning:   "✅",
			protocol.WorkloadStopped:   "⏹",
			protocol.WorkloadError:     "❌",
			protocol.WorkloadRemoved:   "🗑",
		}[w.Status]
		gpuInfo := "CPU"
		if w.GPUIndex >= 0 {
			gpuInfo = fmt.Sprintf("GPU%d", w.GPUIndex)
		}
		b.WriteString(fmt.Sprintf("%s *%s* — %s | %s | %s\n",
			statusEmoji, w.ID, w.Type, w.NodeID, gpuInfo))
		if w.Account != "" {
			b.WriteString(fmt.Sprintf("   Account: %s\n", w.Account))
		}
	}
	return b.String()
}

func (t *TelegramBot) cmdWorkloadAdd(args []string) string {
	if t.WLMgr == nil {
		return "Workload manager not initialized"
	}
	if len(args) < 3 {
		return "Usage: `/workload add <lightning_ai|colab|custom> <account> [gpu_index]`\nExample: `/workload add lightning_ai user-1 0`"
	}
	wlType := protocol.WorkloadType(args[2])
	account := ""
	if len(args) > 3 {
		account = args[3]
	}
	gpuIdx := -1
	if len(args) > 4 {
		gpuIdx, _ = strconv.Atoi(args[4])
	}

	switch wlType {
	case protocol.WorkloadLightningAI, protocol.WorkloadColab, protocol.WorkloadCustom:
	default:
		return "Invalid type. Use: lightning_ai, colab, or custom"
	}

	// Pick best node automatically (with locality awareness)
	nodeID := t.WLMgr.PickBestNode(wlType == protocol.WorkloadLightningAI, wlType == protocol.WorkloadCustom, nil)
	if nodeID == "" {
		return "No alive nodes available to deploy workload"
	}

	creds := make(map[string]string)
	resources := make(map[string]string)

	_, err := t.WLMgr.DeployWorkload(nodeID, wlType, account, creds, gpuIdx, resources)
	if err != nil {
		return fmt.Sprintf("Deploy failed: %v", err)
	}

	return fmt.Sprintf("✅ Deployed %s workload on %s (account: %s, gpu: %d)\nUse `/workloads` to see all", wlType, nodeID, account, gpuIdx)
}

func (t *TelegramBot) cmdWorkloadRemove(args []string) string {
	if t.WLMgr == nil {
		return "Workload manager not initialized"
	}
	if len(args) < 3 {
		return "Usage: `/workload remove <workload_id>`"
	}
	wlID := args[3]
	if err := t.WLMgr.RemoveWorkload(wlID); err != nil {
		return fmt.Sprintf("Remove failed: %v", err)
	}
	return fmt.Sprintf("🗑 Removed workload %s", wlID)
}

func (t *TelegramBot) cmdHelp() string {
	return `*OmegaVPS Commands*

*Basic*
/status           — Fleet summary
/nodes [group]    — Detailed node list (optional group filter)
/groups           — List groups with members
/optimize [group] — Auto-compact all nodes (or group)
/revive <id|group:g>  — Reboot via provider API
/shutdown <id|group:g> — Remote shutdown
/exec <id> <cmd>  — Run command on node
/traffic          — Traffic rates per node

*Scaling*
/scale [group] [N]     — Set desired nodes for a circuit
/autoscale <group> ...  — Configure auto-scaling
/describe <group>       — Show full circuit details
/rollout start <g> <v> — Rolling update
/rollout status <group> — Check rollout
/rollback <group>      — Rollback update

*Workloads (Multi-Instance CLI)*
/workloads            — List all running CLI workloads
/workload add <type> <account> [gpu] — Deploy Lightning AI / Colab CLI on best node
/workload remove <id> — Remove a workload

*Mesh (Resource Pooling)*
/offer <node> <type>  — Set node offering (full, cpu, gpu, bw, storage)
/reservoir            — Show combined resource pool across all nodes
/trace <node>         — Diagnose node health and get fix suggestions

*Admin*
/execwhitelist        — Show allowed /exec commands
/help                 — This message`
}

func (t *TelegramBot) SendMessage(text string) {
	for _, chatID := range t.ChatIDs {
		msg := tgbotapi.NewMessage(chatID, text)
		msg.ParseMode = "Markdown"
		if _, err := t.Bot.Send(msg); err != nil {
			slog.Warn("[Bot] Send to failed:", "id", chatID, "err", err)
		}
	}
}

func (t *TelegramBot) SendAlert(nodeID, status string) {
	text := fmt.Sprintf("🚨 *ALERT:* Node %s is *%s*!", nodeID, status)
	for _, chatID := range t.ChatIDs {
		msg := tgbotapi.NewMessage(chatID, text)
		msg.ParseMode = "Markdown"
		if _, err := t.Bot.Send(msg); err != nil {
			slog.Warn("[Bot] Alert send to failed:", "id", chatID, "err", err)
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
