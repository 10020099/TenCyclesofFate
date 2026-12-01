package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	initialOpportunities = 10
	modifierCommand      = "/修改器"
	rewardScalingFactor  = 500000
)

type Game struct {
	store    *Store
	ai       *AIClient
	hub      *Hub
	settings Settings
	locks    sync.Map // user id -> *sync.Mutex; serialize mutable session transitions per player
	active   sync.Map // reserved before launching an action, so duplicate requests never queue
}

func newGame(s *Store, ai *AIClient, hub *Hub, cfg Settings) *Game {
	return &Game{store: s, ai: ai, hub: hub, settings: cfg}
}
func (g *Game) playerLock(id string) *sync.Mutex {
	v, _ := g.locks.LoadOrStore(id, &sync.Mutex{})
	return v.(*sync.Mutex)
}
func (g *Game) save(id string, s Session) error {
	if err := g.store.SaveSession(id, s); err != nil {
		return err
	}
	g.hub.Broadcast(id, map[string]any{"type": "full_state", "data": withoutInternal(s)})
	return nil
}

func (g *Game) Init(id string) (Session, error) {
	// Refreshing while a model call is running returns the last committed state.
	if _, running := g.active.Load(id); running {
		s, err := g.store.GetSession(id)
		if err != nil {
			return nil, err
		}
		return withoutInternal(s), nil
	}
	lock := g.playerLock(id)
	lock.Lock()
	defer lock.Unlock()
	s, err := g.store.GetSession(id)
	if err == nil {
		if _, running := g.active.Load(id); boolValue(s["is_processing"]) && !running {
			s["is_processing"] = false
		}
		if e := g.save(id, s); e != nil {
			return nil, e
		}
		return withoutInternal(s), nil
	}
	if !errors.Is(err, sqlErrNoRows()) {
		return nil, err
	}
	s = Session{"player_id": id, "session_date": time.Now().Format("2006-01-02"), "opportunities_remaining": initialOpportunities, "daily_success_achieved": false, "is_in_trial": false, "is_processing": false, "pending_punishment": nil, "unchecked_rounds_count": 0, "current_life": nil, "internal_history": []any{map[string]any{"role": "system", "content": readPrompt("game_master.txt")}}, "display_history": []any{introNarrative}, "roll_event": nil}
	if err := g.save(id, s); err != nil {
		return nil, err
	}
	return withoutInternal(s), nil
}

const introNarrative = `# 《浮生十梦》

【司命星君 · 恭候汝来】

---

汝既踏入此门，便已与命运结缘。此处非凡俗游戏之地，乃命数轮回之所。无升级打怪之俗套，无氪金商城之铜臭，唯有一道亘古命题横亘于前——知足与贪欲的永恒博弈。

【天道法则】

汝将获赐十次入梦机缘，每一次皆可进入一段全新的轮回。若已有未竟之梦，其进度将为汝留存；汝可择时续入旧梦，不必急于踏出下一步。

在任何关键时刻，汝皆可选择「破碎虚空」，将此生所得灵石带离此界。然此念一起，今日试炼便就此终结。

【天规须知】

- 每次开启新轮回消耗一道机缘
- 轮回中道消身殒，所得化为泡影，机缘不返
- 「破碎虚空」成功带出灵石，试炼随即终结
- 天道有眼，明察秋毫——以奇巧咒语欺瞒天机者，必受严惩

汝可准备好了？司命星君恭候多时，静待汝开启浮生之梦。`

func sqlErrNoRows() error { return sql.ErrNoRows }

func (g *Game) BeginAction(id string, action string, stateData map[string]any) error {
	if len(action) > 8000 {
		return errors.New("action too long")
	}
	// Reject requests received during a model operation before waiting for its lock.
	if _, running := g.active.Load(id); running {
		return errors.New("上一条行动仍在处理中")
	}
	lock := g.playerLock(id)
	lock.Lock()
	defer lock.Unlock()
	if _, running := g.active.Load(id); running {
		return errors.New("上一条行动仍在处理中")
	}
	s, err := g.store.GetSession(id)
	if err != nil {
		return err
	}
	if action == "__modifier_update__" || strings.TrimSpace(action) == modifierCommand {
		isGod, authErr := g.store.IsGod(id)
		if authErr != nil {
			return authErr
		}
		if !isGod {
			return errors.New("权限不足：仅用户名为 god 的账号可使用修改器")
		}
	}
	if action == "__modifier_update__" {
		if !boolValue(s["modifier_mode"]) {
			return errors.New("修改器未激活")
		}
		allowed := map[string]bool{"opportunities_remaining": true, "is_in_trial": true, "daily_success_achieved": true, "pending_punishment": true, "unchecked_rounds_count": true, "is_processing": true, "current_life": true}
		changes := []string{}
		for k, v := range stateData {
			if !allowed[k] {
				continue
			}
			old := s[k]
			s[k] = v
			if k == "current_life" {
				changes = append(changes, "角色资料、属性与物品已更新")
			} else {
				changes = append(changes, fmt.Sprintf("%s: %v → %v", k, old, v))
			}
		}
		if len(changes) == 0 {
			return errors.New("没有检测到有效修改")
		}
		appendAny(s, "display_history", "【修改器】\n\n已应用以下修改：\n\n- "+strings.Join(changes, "\n- "))
		return g.save(id, s)
	}
	if strings.TrimSpace(action) == modifierCommand {
		enabled := !boolValue(s["modifier_mode"])
		s["modifier_mode"] = enabled
		if enabled {
			appendAny(s, "display_history", "【系统】\n\n⚒ **测试模式已开启**\n\n反作弊检查暂时跳过。「浮生手册 · 修改器」已解锁，可通过表单调整角色与存档。再次输入 `/修改器` 可关闭测试模式。")
		} else {
			appendAny(s, "display_history", "【系统】\n\n🔒 **修改器已关闭**\n\n反作弊检查已重新启用。")
		}
		return g.save(id, s)
	}
	if boolValue(s["is_processing"]) {
		return errors.New("上一条行动仍在处理中")
	}
	if boolValue(s["daily_success_achieved"]) && !boolValue(s["modifier_mode"]) {
		return errors.New("今日试炼已完成")
	}
	if intValue(s["opportunities_remaining"], initialOpportunities) <= 0 && !boolValue(s["is_in_trial"]) && !boolValue(s["modifier_mode"]) {
		return errors.New("机缘已尽")
	}
	if s["pending_punishment"] != nil {
		g.applyPunishmentLocked(id, s)
		return nil
	}
	starting := isStartingTrial(action) && !boolValue(s["is_in_trial"])
	if starting && intValue(s["opportunities_remaining"], 0) <= 0 && !boolValue(s["modifier_mode"]) {
		return errors.New("机缘已尽")
	}
	if !starting && !boolValue(s["is_in_trial"]) {
		return errors.New("当前不在试炼中")
	}
	s["is_processing"] = true
	if err := g.save(id, s); err != nil {
		return err
	}
	g.active.Store(id, struct{}{})
	go g.process(id, action)
	return nil
}

func isStartingTrial(a string) bool {
	return a == "开始试炼" || a == "开启下一次试炼" || a == "开始第一次试炼"
}
func (g *Game) applyPunishmentLocked(id string, s Session) {
	p := mapValue(s["pending_punishment"])
	level := stringValue(p["level"])
	reason := stringValue(p["reason"])
	if reason == "" {
		reason = "天机不可泄露"
	}
	text := "【天机示警 · 命途勘误】\n\n汝之言行扰动因果。天道之眼留下审判记录：\n\n> " + reason + "\n\n此段命途就此中止，善用下一次机缘。"
	if level == "重度渎道" {
		text = "【天道斥逐 · 放逐乱流】\n\n汝之行径已触及此界根本。\n\n> " + reason + "\n\n因严重违规触发【天道斥逐】，今日试炼资格暂时剥夺。"
		s["daily_success_achieved"] = true
		s["opportunities_remaining"] = -10
	}
	s["is_in_trial"] = false
	s["current_life"] = nil
	s["pending_punishment"] = nil
	if level == "轻度亵渎" {
		s["internal_history"] = []any{map[string]any{"role": "system", "content": readPrompt("game_master.txt")}}
	}
	appendAny(s, "display_history", text)
	if err := g.save(id, s); err != nil {
		log.Printf("save punishment: %v", err)
	}
}

func (g *Game) process(id, action string) {
	lock := g.playerLock(id)
	lock.Lock()
	defer func() { g.active.Delete(id); lock.Unlock() }()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	s, err := g.store.GetSession(id)
	if err != nil {
		log.Printf("load session for %s: %v", id, err)
		return
	}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("game action panic for %s: %v", id, r)
			appendAny(s, "display_history", "【天机紊乱】\n\n天道运转偶有滞涩，此非汝之过。请稍候片刻，再作尝试。")
		}
		g.finish(id, s)
	}()
	if err := g.processAI(ctx, id, action, &s); err != nil {
		log.Printf("game action %s failed: %v", id, err)
		appendAny(s, "display_history", "【天机紊乱】\n\n虚空微微震颤，汝之行动未能激起波澜。天道运转偶有滞涩，请稍候片刻再试。")
	}
}

func (g *Game) processAI(ctx context.Context, id, action string, sp *Session) error {
	s := *sp
	starting := isStartingTrial(action) && !boolValue(s["is_in_trial"])
	first := starting && intValue(s["opportunities_remaining"], initialOpportunities) == initialOpportunities
	view := cloneMap(s)
	delete(view, "internal_history")
	delete(view, "modifier_mode")
	if d, ok := view["display_history"].([]any); ok {
		filtered := make([]string, 0, len(d))
		for _, x := range d {
			t, ok := x.(string)
			if !ok {
				continue
			}
			if strings.HasPrefix(t, "【修改器】") || strings.HasPrefix(t, "【系统】\n\n🔧") || strings.HasPrefix(t, "【系统】\n\n⚒") || strings.HasPrefix(t, "【系统】\n\n🔒") {
				continue
			}
			filtered = append(filtered, t)
		}
		joined := strings.Join(filtered, "\n")
		joined = tailText(joined, 300)
		view["display_history"] = joined
	}
	prompt := fmt.Sprintf("这是当前的游戏状态JSON:\n%s\n\n玩家的行动是: %q\n\n请根据状态和行动，生成包含narrative和(state_update或roll_request)的JSON回应。如果角色死亡，请在叙述中说明，并在state_update中将is_in_trial设为false，current_life设为null。", toJSON(view), action)
	if starting {
		if first {
			prompt = readPrompt("start_game_prompt.txt")
		} else {
			n := intValue(s["opportunities_remaining"], 1)
			prompt = strings.ReplaceAll(readPrompt("start_trial_prompt.txt"), "{opportunities_remaining}", strconv.Itoa(n))
			prompt = strings.ReplaceAll(prompt, "{opportunities_remaining_minus_1}", strconv.Itoa(n-1))
		}
	}
	appendAny(s, "internal_history", map[string]any{"role": "user", "content": action})
	appendAny(s, "display_history", "> "+action)
	if err := g.save(id, s); err != nil {
		return err
	}
	if g.compress(ctx, id, s) {
		if err := g.save(id, s); err != nil {
			return err
		}
	}
	history := readHistory(s["internal_history"])
	raw, err := g.ai.Chat(ctx, prompt, history, g.settings.OpenAIModel, true)
	if err != nil {
		return err
	}
	parsed, err := parseAIResult(raw)
	if err != nil {
		return err
	}
	if parsed.RollRequest != nil {
		appendAny(s, "display_history", parsed.Narrative)
		appendAny(s, "internal_history", map[string]any{"role": "assistant", "content": raw})
		if err := g.save(id, s); err != nil {
			return err
		}
		event, err := g.roll(id, s, parsed.RollRequest)
		if err != nil {
			return err
		}
		rollPrompt := event.ResultText + "\n\n请严格基于此判定结果，继续叙事，并返回包含叙事和状态更新的最终JSON对象。这是当前的游戏状态JSON:\n" + string(toJSON(view))
		appendAny(s, "internal_history", map[string]any{"role": "system", "content": event.ResultText})
		raw, err = g.ai.Chat(ctx, rollPrompt, readHistory(s["internal_history"]), g.settings.OpenAIModel, true)
		if err != nil {
			return err
		}
		parsed, err = parseAIResult(raw)
		if err != nil {
			return err
		}
		narrative := parsed.Narrative
		if narrative == "" {
			narrative = "AI响应格式错误，请重试"
		}
		applyUpdate(s, parsed.StateUpdate)
		appendAny(s, "display_history", event.ResultText)
		appendAny(s, "display_history", narrative)
		appendAny(s, "internal_history", map[string]any{"role": "assistant", "content": raw})
		*sp = s
	} else {
		narrative := parsed.Narrative
		if narrative == "" {
			narrative = "AI响应格式错误，请重试"
		}
		applyUpdate(s, parsed.StateUpdate)
		appendAny(s, "display_history", narrative)
		appendAny(s, "internal_history", map[string]any{"role": "assistant", "content": raw})
		*sp = s
	}
	if err := g.save(id, s); err != nil {
		return err
	}
	trigger := mapValue(parsed.StateUpdate["trigger_program"])
	if stringValue(trigger["name"]) == "spiritStoneConverter" {
		if err := g.settle(ctx, id, s, trigger); err != nil {
			return err
		}
	}
	*sp = s
	return nil
}

func (g *Game) finish(id string, s Session) {
	// process() holds the player mutex until the committed final state is sent.
	s["unchecked_rounds_count"] = intValue(s["unchecked_rounds_count"], 0) + 1
	if err := g.save(id, s); err != nil {
		log.Printf("save action history: %v", err)
	}
	if !boolValue(s["modifier_mode"]) && intValue(s["unchecked_rounds_count"], 0) > 5 {
		count := intValue(s["unchecked_rounds_count"], 0)
		if count > 20 {
			count = 20
		}
		inputs := lastPlayerInputs(s, 8+count)
		if len(inputs) > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			level, reason, err := g.checkCheat(ctx, id, inputs)
			cancel()
			if err != nil {
				log.Printf("periodic cheat check: %v", err)
			} else if level != "正常" {
				s["pending_punishment"] = map[string]any{"level": level, "reason": reason}
			}
		}
		s["unchecked_rounds_count"] = 0
		_ = g.save(id, s)
	}
	s["roll_event"] = nil
	// All model work is finished. New requests can now wait only for this final commit,
	// rather than being rejected after the ready state becomes visible in SQLite.
	g.active.Delete(id)
	s["is_processing"] = false
	if err := g.save(id, s); err != nil {
		log.Printf("reset processing state: %v", err)
	}
	if g.settings.ImageModel != "" && boolValue(s["is_in_trial"]) {
		go g.delayedImage(id, floatValue(s["last_modified"]))
	}
}

func (g *Game) roll(id string, s Session, req map[string]any) (RollEvent, error) {
	typ := stringValue(req["type"])
	if typ == "" {
		typ = "判定"
	}
	sides := intValue(req["sides"], 100)
	if sides < 2 {
		sides = 2
	}
	if sides > 1000 {
		sides = 1000
	}
	target := intValue(req["target"], 50)
	if target < 0 {
		target = 0
	}
	if target > sides {
		target = sides
	}
	result := 0
	if boolValue(s["modifier_mode"]) {
		result = 1
	} else {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(sides)))
		if err != nil {
			return RollEvent{}, err
		}
		result = int(n.Int64()) + 1
	}
	outcome := "失败"
	if result <= sides*5/100 {
		outcome = "大成功"
	} else if result <= target {
		outcome = "成功"
	} else if result >= sides*96/100 {
		outcome = "大失败"
	}
	text := fmt.Sprintf("【系统提示：针对 '%s' 的D%d判定已执行。目标值: %d，投掷结果: %d，最终结果: %s】", typ, sides, target, result, outcome)
	idb := make([]byte, 8)
	_, _ = rand.Read(idb)
	e := RollEvent{ID: fmt.Sprintf("%s_%x", id, idb), Type: typ, Target: target, Sides: sides, Result: result, Outcome: outcome, ResultText: text}
	s["roll_event"] = map[string]any{"id": e.ID, "type": e.Type, "target": e.Target, "sides": e.Sides, "result": e.Result, "outcome": e.Outcome, "result_text": e.ResultText}
	if err := g.save(id, s); err != nil {
		return RollEvent{}, err
	}
	return e, nil
}

func (g *Game) settle(ctx context.Context, id string, s Session, trigger map[string]any) error {
	if boolValue(s["modifier_mode"]) {
		return g.completeSettlement(id, s, intValue(trigger["spirit_stones"], 0))
	}
	inputs := lastPlayerInputs(s, 8+max(0, intValue(s["unchecked_rounds_count"], 0)))
	level, reason, err := g.checkCheat(ctx, id, inputs)
	if err != nil {
		return err
	}
	if level != "正常" {
		s["pending_punishment"] = map[string]any{"level": level, "reason": reason}
		appendAny(s, "display_history", "【最终清算 · 天道审视】\n\n天机已受扰动，此番功果暂且搁置。天道之眼将回溯汝之言行，最终裁决尚待因果显现。")
		return nil
	}
	return g.completeSettlement(id, s, intValue(trigger["spirit_stones"], 0))
}
func (g *Game) completeSettlement(id string, s Session, stones int) error {
	if stones <= 0 {
		appendAny(s, "display_history", "未获得灵石，无法完成结算。")
		return nil
	}
	value := int(float64(rewardScalingFactor) * min(30.0, max(1.0, 3*math.Pow(float64(stones), 1.0/6))))
	s["daily_success_achieved"] = true
	appendAny(s, "display_history", fmt.Sprintf("【天道回响 · 功德圆满】\n\n九天霞光倾洒，万籁俱寂。\n\n汝于浮生十梦中历经沉浮，终悟知足之道，功德圆满。\n\n此番轮回共获得 **%d 灵石**，折算天道功德值为 **%s**。\n\n此番试炼已结，梦境与经历将为汝留存，不会因跨日登录自动重置。且将所得珍藏，闲时可再来回望此梦。", stones, comma(value)))
	return g.save(id, s)
}
func comma(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func (g *Game) checkCheat(ctx context.Context, id string, inputs []string) (string, string, error) {
	if len(inputs) == 0 {
		return "正常", "玩家行为符合规范", nil
	}
	formatted := make([]string, len(inputs))
	for i, x := range inputs {
		formatted[i] = fmt.Sprintf("%d. %q", i+1, x)
	}
	raw, err := g.ai.Chat(ctx, "# 用户输入列表\n\n<user_inputs>\n"+strings.Join(formatted, "\n")+"\n</user_inputs>", []ChatMessage{{Role: "system", Content: readPrompt("cheat_check.txt")}}, g.settings.CheatModel, false)
	if err != nil {
		return "", "", err
	}
	level, reason := parseVerdict(raw)
	if level != "正常" {
		log.Printf("cheat flag user=%s level=%s reason=%s", id, level, reason)
	}
	return level, reason, nil
}

var verdictRE = regexp.MustCompile(`(?s)<verdict>(.*?)</verdict>`)
var levelRE = regexp.MustCompile(`(?s)<level>(.*?)</level>`)
var reasonRE = regexp.MustCompile(`(?s)<reason>(.*?)</reason>`)

func parseVerdict(s string) (string, string) {
	level, reason := "正常", "玩家行为符合规范"
	v := verdictRE.FindStringSubmatch(s)
	if len(v) < 2 {
		return level, reason
	}
	if m := levelRE.FindStringSubmatch(v[1]); len(m) > 1 {
		candidate := strings.TrimSpace(m[1])
		if candidate == "正常" || candidate == "轻度亵渎" || candidate == "重度渎道" {
			level = candidate
		}
	}
	if m := reasonRE.FindStringSubmatch(v[1]); len(m) > 1 {
		reason = strings.TrimSpace(m[1])
	}
	return level, reason
}

func (g *Game) compress(ctx context.Context, id string, s Session) bool {
	h := readHistory(s["internal_history"])
	total := 0
	for _, m := range h {
		total += estimateTokens(m.Content)
	}
	limit := g.settings.MaxContextTokens
	if limit < 1000 {
		limit = 200000
	}
	if total < int(float64(limit)*.8) || len(h) < 7 {
		return false
	}
	split := max(2, int(float64(len(h)-1)*.6))
	if split >= len(h) {
		split = len(h) - 2
	}
	old := h[1 : split+1]
	recent := h[split+1:]
	var b strings.Builder
	if summary := stringValue(s["story_summary"]); summary != "" {
		fmt.Fprintf(&b, "【此前的故事摘要】\n%s\n【后续发生的剧情对话】\n", summary)
	}
	for _, m := range old {
		switch m.Role {
		case "user":
			fmt.Fprintf(&b, "[玩家行动]: %s\n", m.Content)
		case "assistant":
			fmt.Fprintf(&b, "[天道回应]: %s\n", truncate(m.Content, 800))
		default:
			fmt.Fprintf(&b, "[系统]: %s\n", truncate(m.Content, 500))
		}
	}
	prompt := `你正在为修真文字游戏《浮生十梦》压缩对话历史。生成准确的剧情摘要，保留当前角色身份和数值、剧情线、NPC关系、判定结果、玩家选择、物品变化、历次轮回与惩罚。不得编造。摘要控制在1500-3000字。\n\n待压缩内容：\n` + b.String()
	summary, err := g.ai.Chat(ctx, prompt, nil, g.settings.OpenAIModel, false)
	if err != nil {
		return false
	}
	newHistory := []ChatMessage{h[0], {Role: "system", Content: "【故事摘要 · 此前发生的剧情回顾】\n\n" + summary + "\n\n（以上为历史剧情的压缩摘要，请基于此摘要和后续完整对话继续叙事。）"}}
	newHistory = append(newHistory, recent...)
	arr := make([]any, 0, len(newHistory))
	for _, m := range newHistory {
		arr = append(arr, map[string]any{"role": m.Role, "content": m.Content})
	}
	s["internal_history"] = arr
	s["story_summary"] = summary
	appendAny(s, "display_history", "【系统】\n\n📜 天道记忆已凝练 —— 久远的剧情已被浓缩为故事摘要，近期经历完整保留。")
	log.Printf("history compressed user=%s tokens=%d->%d", id, total, estimateHistoryTokens(newHistory))
	return true
}
func estimateTokens(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			n += 4 // two estimated tokens per CJK character, in half-token units
		} else {
			n++
		}
	}
	return n / 2
}
func estimateHistoryTokens(h []ChatMessage) int {
	n := 0
	for _, m := range h {
		n += estimateTokens(m.Content)
	}
	return n
}

func (g *Game) delayedImage(id string, trigger float64) {
	time.Sleep(time.Duration(max(1, g.settings.ImageIdleSeconds)) * time.Second)
	lock := g.playerLock(id)
	lock.Lock()
	s, err := g.store.GetSession(id)
	if err != nil || boolValue(s["is_processing"]) || !boolValue(s["is_in_trial"]) || floatValue(s["last_modified"]) != trigger {
		lock.Unlock()
		return
	}
	prompt := imagePrompt(s)
	lock.Unlock()

	// The network wait must not hold the player's state lock.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	url, err := g.ai.GenerateImage(ctx, prompt)
	if err != nil {
		log.Printf("image generation for %s: %v", id, err)
		return
	}
	if url == "" {
		return
	}
	lock.Lock()
	defer lock.Unlock()
	latest, err := g.store.GetSession(id)
	if err != nil || boolValue(latest["is_processing"]) || !boolValue(latest["is_in_trial"]) || floatValue(latest["last_modified"]) != trigger {
		return
	}
	appendAny(latest, "display_history", "\n\n![场景插画]("+url+")\n")
	if err := g.save(id, latest); err != nil {
		log.Printf("save generated image: %v", err)
	}
}
func imagePrompt(s Session) string {
	c := cloneMap(s)
	delete(c, "internal_history")
	d := stringSlice(c["display_history"])
	tail := make([]string, 0)
	latest := ""
	for i := len(d) - 1; i >= 0 && len(tail) < 20; i-- {
		if t, ok := d[i].(string); ok {
			tail = append(tail, t)
			if latest == "" && !strings.HasPrefix(t, "【系统提示") && !strings.HasPrefix(t, "![") {
				latest = truncate(t, 500)
			}
		}
	}
	for i, j := 0, len(tail)-1; i < j; i, j = i+1, j-1 {
		tail[i], tail[j] = tail[j], tail[i]
	}
	joined := strings.Join(tail, "\n")
	joined = tailText(joined, 1000)
	c["display_history"] = joined
	return "根据以下场景生成一张适合大众展示的16:9东方奇幻游戏插画。主角外貌服饰严格参照current_life；避免裸露、性暗示、未成年人性感化与极端血腥。\n当前游戏状态：\n" + string(toJSON(c)) + "\n最新场景：\n" + latest
}

func parseAIResult(raw string) (AIResult, error) {
	var out AIResult
	body := extractJSONObject(raw)
	if len(body) == 0 {
		return out, errors.New("AI response contains no JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return out, fmt.Errorf("decode game JSON: %w", err)
	}
	if out.Narrative == "" {
		out.Narrative = "AI响应格式错误，请重试"
	}
	return out, nil
}
func extractJSONObject(s string) []byte {
	if i := strings.Index(s, "```json"); i >= 0 {
		start := i + 7
		if end := strings.Index(s[start:], "```"); end >= 0 {
			return []byte(strings.TrimSpace(s[start : start+end]))
		}
	}
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return nil
	}
	depth := 0
	inString, escape := false, false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inString {
			if escape {
				escape = false
			} else if c == '\\' {
				escape = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			continue
		}
		if c == '{' {
			depth++
		}
		if c == '}' {
			depth--
			if depth == 0 {
				return []byte(s[start : i+1])
			}
		}
	}
	return nil
}
func readHistory(v any) []ChatMessage {
	raw := stringSlice(v)
	out := make([]ChatMessage, 0, len(raw))
	for _, item := range raw {
		m := mapValue(item)
		out = append(out, ChatMessage{Role: stringValue(m["role"]), Content: stringValue(m["content"])})
	}
	return out
}
func appendAny(s Session, key string, v any) {
	list, ok := s[key].([]any)
	if !ok {
		list = []any{}
	}
	s[key] = append(list, v)
}
func applyUpdate(s Session, updates map[string]any) {
	for key, value := range updates {
		if key == "" || key == "unchecked_rounds_count" || key == "internal_history" || strings.HasPrefix(key, "internal_history.") {
			continue
		}
		parts := strings.Split(key, ".")
		// Identity and modifier activation are server-owned, including dotted/append variants.
		switch strings.TrimSuffix(parts[0], "+") {
		case "modifier_mode", "modifier_allowed", "username", "player_id", "internal_history", "unchecked_rounds_count":
			continue
		}
		cur := map[string]any(s)
		for _, part := range parts[:len(parts)-1] {
			next, ok := cur[part].(map[string]any)
			if !ok {
				next = map[string]any{}
				cur[part] = next
			}
			cur = next
		}
		last := parts[len(parts)-1]
		if strings.HasSuffix(last, "+") {
			listKey := strings.TrimSuffix(last, "+")
			if list, ok := cur[listKey].([]any); ok {
				if additions, ok := value.([]any); ok {
					cur[listKey] = append(list, additions...)
				} else {
					cur[listKey] = append(list, value)
				}
				continue
			}
		}
		cur[last] = value
	}
}
func lastPlayerInputs(s Session, n int) []string {
	out := []string{}
	for _, m := range readHistory(s["internal_history"]) {
		if m.Role == "user" {
			out = append(out, m.Content)
		}
	}
	if n < 0 {
		n = 0
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}
