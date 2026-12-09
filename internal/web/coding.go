package web

import "net/http"

// A kind: coding project is a task for Scheff of Staff's coding agent,
// not a piece of writing: its request is the record of what the agent
// ran. The writer doesn't list one, sends the editor's URL for one to its
// page on the hub, and refuses every write to it. The store refuses those
// writes on its own (store.ErrCodingTask); the handlers check first so a
// refused request costs no model call and says why.

// codingTaskMsg is what a refused request for a coding task says.
const codingTaskMsg = "This is a coding task: its request is the record of what the coding agent ran, so it isn't edited in the writer."

// refuseCoding answers a request for a coding task with codingTaskMsg,
// through the handler's own error writer, and reports whether it did.
func (s *server) refuseCoding(w http.ResponseWriter, slug string, answer func(http.ResponseWriter, string)) bool {
	if !s.cfg.Store.IsCoding(slug) {
		return false
	}
	answer(w, codingTaskMsg)
	return true
}

// plainConflict answers with a 409 and the message as plain text.
func plainConflict(w http.ResponseWriter, msg string) {
	http.Error(w, msg, http.StatusConflict)
}
