package core

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/kerbyfc/telegram-bridge/internal/store"
)

// continuedTrace — след передачи беседы: запись `continued-in` в конце транскрипта прежней
// сессии. Её пишет клиент ровно в момент передачи беседы новому процессу, и другого следа
// продолжение не оставляет.
type continuedTrace struct {
	Type                 string `json:"type"`
	Timestamp            string `json:"timestamp"`
	SessionID            string `json:"sessionId"`
	ContinuedInSessionID string `json:"continuedInSessionId"`
}

// traceTail — сколько последних байтов транскрипта читает поиск следа: запись `continued-in`
// стоит в конце файла прежней сессии, читать месяцы беседы ради неё не нужно.
const traceTail = 64 * 1024

// predecessor — id сессии, чью беседу продолжает sid: след `continued-in` в конце транскриптов
// проекта. Транскрипты Claude Code лежат в каталоге `projects` корня статусной строки, служба
// знает его из настроек (`Config.Statusline`). Следов несколько — самый свежий; их нет — пустая
// строка: продолжение — свойство приветствия, а не отказ ему.
func (c *Core) predecessor(sid string) string {
	if sid == "" {
		return ""
	}

	projects := filepath.Join(c.cfg.Statusline(), "projects")
	entries, err := os.ReadDir(projects)
	if err != nil {
		return ""
	}

	pred, fresh := "", ""
	for _, project := range entries {
		if !project.IsDir() {
			continue
		}

		files, err := os.ReadDir(filepath.Join(projects, project.Name()))
		if err != nil {
			continue
		}

		for _, file := range files {
			if file.IsDir() || !strings.HasSuffix(file.Name(), ".jsonl") {
				continue
			}

			trace, ok := continuedIn(filepath.Join(projects, project.Name(), file.Name()), sid)
			if !ok {
				continue
			}
			if pred == "" || trace.Timestamp > fresh {
				pred, fresh = trace.SessionID, trace.Timestamp
			}
		}
	}

	return pred
}

// continuedIn читает конец файла транскрипта и отдаёт его след передачи беседы sid; следа нет —
// false. Строка, не разбирающаяся, следом не считается: хвост читается от середины строки, и
// чужой транскрипт служба не чинит.
func continuedIn(path, sid string) (continuedTrace, bool) {
	file, err := os.Open(path)
	if err != nil {
		return continuedTrace{}, false
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return continuedTrace{}, false
	}
	if offset := info.Size() - traceTail; offset > 0 {
		if _, err := file.Seek(offset, io.SeekStart); err != nil {
			return continuedTrace{}, false
		}
	}

	tail, err := io.ReadAll(file)
	if err != nil {
		return continuedTrace{}, false
	}

	var found continuedTrace
	for _, line := range strings.Split(string(tail), "\n") {
		var trace continuedTrace
		if json.Unmarshal([]byte(line), &trace) != nil {
			continue
		}
		if trace.Type == "continued-in" && trace.ContinuedInSessionID == sid &&
			(found.Timestamp == "" || trace.Timestamp > found.Timestamp) {
			found = trace
		}
	}

	return found, found.SessionID != ""
}

// handOver переносит режим и тему прежней сессии к продолжающей её беседу: слово из темы доходит
// до той сессии, где идёт работа, а не до прежней. Прежняя, которой передавать нечего или которая
// уже похоронена (её тема закрыта, и наследовать закрытую тему нечем), передачей не считается.
// Идёт под замком состояния, в приветствии новой сессии: след нашёлся до замка, сама передача —
// с ним. Возвращает прежнюю сессию, потерявшую режим; передачи не было — nil.
func (c *Core) handOver(sess *Session, predecessor string) *Session {
	old := c.session(predecessor)
	if old == nil || old == sess || old.disk.Buried {
		return nil
	}
	if old.disk.TopicID == 0 && !old.disk.Mode && !old.disk.ModeOnReturn {
		return nil
	}

	sess.disk.Mode = old.disk.Mode || old.disk.ModeOnReturn

	// тема передаётся, только пока она известна реестру: тему, снесённую руками, продолжение
	// держать не может, и прежней нечему её возвращать
	if topicID := old.disk.TopicID; topicID != 0 {
		if _, known := c.topics.ByIDLookup(topicID); known {
			sess.disk.TopicID = topicID
			sess.disk.TopicName = old.disk.TopicName
			sess.disk.AutoName = old.disk.AutoName
		}
	}

	old.disk.Mode = false
	old.disk.ModeOnReturn = false
	old.disk.TopicID = 0
	old.disk.TopicName = ""

	c.mustSave(old.disk.Save(c.store))
	c.journal(store.Entry{
		Event: "session-continued", Session: sess.disk.ID,
		Outcome: "продолжает " + predecessor, TopicID: sess.disk.TopicID,
	})

	return old
}
