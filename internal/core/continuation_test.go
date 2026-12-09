package core_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/kerbyfc/telegram-bridge/internal/protocol"
)

// writeTrace пишет след передачи беседы, как его оставляет клиент в конце транскрипта прежней
// сессии: каталог `projects` корня статусной строки.
func writeTrace(t *testing.T, root, from, to string) {
	t.Helper()

	trace := filepath.Join(root, "statusline", "projects", "-tmp-work", from+".jsonl")

	err := os.MkdirAll(filepath.Dir(trace), 0o755)
	if err != nil {
		t.Fatal(err)
	}

	body := `{"type":"user","sessionId":"` + from + `"}` + "\n" +
		`{"type":"continued-in","timestamp":"2026-12-09T06:54:43.204Z","sessionId":"` +
		from + `","continuedInSessionId":"` + to + `"}` + "\n"

	err = os.WriteFile(trace, []byte(body), 0o644)
	if err != nil {
		t.Fatal(err)
	}
}

// readSessionFile читает привязку сессии с диска.
func readSessionFile(t *testing.T, root, session string) map[string]any {
	t.Helper()

	body, err := os.ReadFile(filepath.Join(root, "sessions", session+".json"))
	if err != nil {
		t.Fatalf("привязка %s не прочитана: %v", session, err)
	}

	var disk map[string]any

	if err := json.Unmarshal(body, &disk); err != nil {
		t.Fatalf("привязка %s не разобрана: %v", session, err)
	}

	return disk
}

// modeStatus спрашивает у службы режим названной сессии: так делают тонкий клиент и вклад строки.
func modeStatus(rig *rig, caller, asked string) protocol.Response {
	rig.t.Helper()

	conn := rig.tool(caller)
	req := rig.req(protocol.OpModeStatus)
	req.Session = asked

	return rig.do(conn, req)
}

// Продолжение беседы получает режим и тему прежней сессии, а прежняя их теряет: слово из темы
// доходит до той сессии, где идёт работа, а не до прежней. Продолжение без следа остаётся без
// режима и темы.
func TestПродолжениеБеседыНаследуетРежимИТему(t *testing.T) {
	rig := newRig(t)

	// прежняя сессия в режиме с темой «alpha»
	_, on := rig.mod("old", topicAlpha)

	writeTrace(t, rig.root, "old", "new")

	// продолжение говорит службе hello: режим и тема те же
	conn, hello := rig.hello("new", protocol.RoleSession, protocol.KindMod)
	if !hello.OK {
		t.Fatalf("hello продолжения отказал: %+v", hello.Error)
	}
	if hello.Mode != protocol.ModeOn || hello.TopicID != on.TopicID || hello.TopicName != topicAlpha {
		t.Fatalf("продолжение не застало режим и тему прежней: %+v", hello)
	}

	// прежняя потеряла режим и тему: у слова из темы один адресат
	if got := modeStatus(rig, "caller", "old"); got.Mode != protocol.ModeOff {
		t.Fatalf("прежняя сессия держит режим после передачи: %+v", got)
	}
	if got := modeStatus(rig, "caller", "new"); got.Mode != protocol.ModeOn || got.TopicID != on.TopicID {
		t.Fatalf("режим продолжения у службы: %+v", got)
	}

	// слово из темы доходит до продолжающей сессии
	rig.ownerMessage(on.TopicID, "слово владельца")
	if got := rig.waitDelivery(conn); got.Text != "слово владельца" {
		t.Fatalf("слово из темы не дошло до продолжения: %+v", got)
	}

	// на диске прежняя без режима и темы, продолжение с ними
	oldDisk := readSessionFile(t, rig.root, "old")
	if oldDisk["mode"] != false || oldDisk["topic_id"] != float64(0) {
		t.Fatalf("прежняя на диске: %v", oldDisk)
	}
	newDisk := readSessionFile(t, rig.root, "new")
	if newDisk["mode"] != true || newDisk["topic_id"] != float64(on.TopicID) {
		t.Fatalf("продолжение на диске: %v", newDisk)
	}

	// передача осталась в журнале
	found := false
	for _, entry := range rig.journalEvents() {
		if entry.Event == "session-continued" && entry.Session == "new" {
			found = true
		}
	}
	if !found {
		t.Fatal("передачи нет в журнале службы")
	}

	// продолжение без следа остаётся без режима и темы
	_, alone := rig.hello("orphan", protocol.RoleSession, protocol.KindMod)
	if alone.Mode != protocol.ModeOff || alone.TopicID != 0 {
		t.Fatalf("продолжение без следа получило режим: %+v", alone)
	}
}
