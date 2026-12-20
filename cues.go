package main

import (
	"strings"
	"unicode/utf8"
)

// Expression control is delegated to the chat model. The model writes inline
// cue tags in its streamed answer:
//
//	<emo name="happy"/>  or the shorthand  <happy/>
//	<spin/> <bounce/> <burst/>
//
// splitCues removes the tags from the visible lyric text and records each cue
// at its byte offset in that text; the lyric player fires the cue when the
// karaoke clock reaches the word the tag precedes, so the face changes with
// what is being sung rather than when the bytes arrived.

type cueKind int

const (
	cueState cueKind = iota
	cueAction
)

type amCue struct {
	kind cueKind
	name string
	off  int // byte offset in the visible text where the cue sits
}

var cueActions = map[string]bool{"spin": true, "bounce": true, "burst": true}

// cueStates is the set of character states the model may pick: every state of
// the character's eye playlist.
var cueStates = []string{
	"idle", "listening", "thinking", "searching", "working",
	"excited", "surprised", "suspicious", "angry", "drowsy", "happy", "curious",
	"confused", "bored", "proud", "shy", "sad", "laughing", "scared", "playful",
	"celebrate", "sleeping", "waking", "orbit", "radar", "progress", "spawning",
	"humming", "loading", "dictating", "writing", "sending", "receiving",
	"uploading", "notifying", "alerting", "dragging", "bouncing", "powering-down",
}

func isCueState(name string) bool {
	if _, ok := EYE_PLAYLIST[name]; !ok {
		return false
	}
	for _, s := range cueStates {
		if s == name {
			return true
		}
	}
	return false
}

// cueGloss is the model-facing description of each state (system prompt).
var cueGloss = map[string]string{
	"idle": "平静", "listening": "倾听", "thinking": "思考", "searching": "查找",
	"working": "认真干活", "excited": "兴奋", "surprised": "惊讶", "suspicious": "怀疑",
	"angry": "生气", "drowsy": "犯困", "happy": "开心", "curious": "好奇",
	"confused": "困惑", "bored": "无聊", "proud": "得意", "shy": "害羞",
	"sad": "难过", "laughing": "大笑", "scared": "害怕", "playful": "顽皮",
	"celebrate": "庆祝", "sleeping": "睡着", "waking": "刚睡醒", "orbit": "环绕",
	"radar": "扫描", "progress": "推进中", "spawning": "冒出来", "humming": "哼歌",
	"loading": "加载中", "dictating": "听写", "writing": "写字", "sending": "发送",
	"receiving": "接收", "uploading": "上传", "notifying": "提醒", "alerting": "警报",
	"dragging": "被拖动", "bouncing": "蹦蹦跳跳", "powering-down": "关机",
}

// cueTagBodies lists, in lowercase, every tag body the parser may hold back at
// the end of an incomplete stream, without the surrounding angle brackets.
var cueTagBodies = func() []string {
	var out []string
	add := func(s string) { out = append(out, strings.ToLower(s)) }
	for _, s := range cueStates {
		for _, body := range []string{
			`emo name="` + s + `"/`, `emo name="` + s + `"`, `emo name="` + s + `" /`,
			`emo name='` + s + `'`, `emo name=` + s,
			s + `/`, s + ` /`, s, `/` + s,
		} {
			add(body)
		}
	}
	for a := range cueActions {
		add(a + `/`)
		add(a + ` /`)
		add(a)
		add(`/` + a)
	}
	add(`emo`)
	add(`/emo`)
	return out
}()

func allIdent(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// isPartialTag reports whether rest (the stream text after '<', with no '>'
// yet) can still turn into a cue tag when the next chunk arrives.
func isPartialTag(rest string) bool {
	if rest == "" {
		return true
	}
	if rest[0] != '/' && !(rest[0] >= 'a' && rest[0] <= 'z' || rest[0] >= 'A' && rest[0] <= 'Z') {
		return false
	}
	low := strings.ToLower(rest)
	for _, body := range cueTagBodies {
		if strings.HasPrefix(body, low) {
			return true
		}
	}
	// A tag body that is complete but has spaces before '>' may still arrive.
	trimmed := strings.TrimRight(low, " \t")
	if trimmed != low {
		for _, body := range cueTagBodies {
			if body == trimmed {
				return true
			}
		}
	}
	return false
}

// parseCueTag interprets the inside of <...>. isTag is true when the text is
// cue markup that must be stripped; known is true when it names a valid state
// or action (unknown or closing tags are stripped without effect).
func parseCueTag(body string) (cue amCue, known, isTag bool) {
	s := strings.TrimSpace(body)
	if s == "" {
		return amCue{}, false, false
	}
	if strings.HasPrefix(s, "/") {
		name := strings.ToLower(strings.TrimSpace(s[1:]))
		if name == "emo" || isCueState(name) || cueActions[name] {
			return amCue{}, false, true
		}
		return amCue{}, false, false
	}
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "/"))
	low := strings.ToLower(s)
	if low == "emo" {
		return amCue{}, false, true
	}
	if strings.HasPrefix(low, "emo ") || strings.HasPrefix(low, "emo\t") {
		rest := strings.TrimSpace(s[3:])
		restLow := strings.ToLower(rest)
		if !strings.HasPrefix(restLow, "name") {
			return amCue{}, false, true
		}
		rest = strings.TrimSpace(rest[4:])
		if !strings.HasPrefix(rest, "=") {
			return amCue{}, false, true
		}
		rest = strings.TrimSpace(rest[1:])
		rest = strings.Trim(rest, "\"'“”‘’")
		name := strings.ToLower(strings.TrimSpace(rest))
		if isCueState(name) {
			return amCue{kind: cueState, name: name}, true, true
		}
		if cueActions[name] {
			return amCue{kind: cueAction, name: name}, true, true
		}
		return amCue{}, false, true // unknown emotion: strip so markup never shows
	}
	if allIdent(low) {
		if isCueState(low) {
			return amCue{kind: cueState, name: low}, true, true
		}
		if cueActions[low] {
			return amCue{kind: cueAction, name: low}, true, true
		}
		if strings.HasSuffix(strings.TrimSpace(body), "/") {
			return amCue{}, false, true // <dance/>: unknown self-closing tag, strip
		}
	}
	return amCue{}, false, false
}

func isWideCtx(r rune) bool { return isWideRune(r) || isCJKPunctRune(r) }

// splitCues strips cue tags from raw while the answer is still streaming and
// returns the visible text with the cues placed at their byte offsets in it.
// The result is prefix-stable as raw grows: a trailing fragment that may still
// become a tag is held back, and a space the model puts between a tag and CJK
// text (a markup artifact, not a word gap) is dropped once both sides are
// known. A space that would double an already emitted space, or lead the
// text, is dropped as well.
func splitCues(raw string) (string, []amCue) { return splitCuesMode(raw, false) }

// splitCuesFinal is splitCues for the finished answer: held-back text that
// never became a tag is released as visible text.
func splitCuesFinal(raw string) (string, []amCue) { return splitCuesMode(raw, true) }

func splitCuesMode(raw string, final bool) (string, []amCue) {
	var sb strings.Builder
	var cues []amCue
	for i := 0; i < len(raw); {
		if raw[i] != '<' {
			sb.WriteByte(raw[i])
			i++
			continue
		}
		j := i + 1
		for j < len(raw) && j-i <= 64 && raw[j] != '>' && raw[j] != '\n' && raw[j] != '<' {
			j++
		}
		if j < len(raw) && raw[j] == '>' && j-i <= 64 {
			if cue, known, isTag := parseCueTag(raw[i+1 : j]); isTag {
				if known {
					cues = append(cues, amCue{kind: cue.kind, name: cue.name, off: sb.Len()})
				}
				i = j + 1
				if i < len(raw) && raw[i] == ' ' {
					// A space right after a stripped tag: drop it when it would
					// double a space already emitted (or lead the text), and
					// between CJK runes, where it is markup, not a word gap.
					last := lastVisibleByte(sb.String())
					if sb.Len() == 0 || last == ' ' || last == '\t' || last == '\n' {
						i++
					} else if endsWideCtx(sb.String()) {
						if !final && !utf8.FullRuneInString(raw[i+1:]) {
							break // hold the space until the next rune is known
						}
						if r, _ := utf8.DecodeRuneInString(raw[i+1:]); isWideCtx(r) {
							i++
						}
					}
				}
				continue
			}
			sb.WriteByte('<')
			i++
			continue
		}
		if !final && isPartialTag(raw[i+1:]) {
			break
		}
		sb.WriteByte('<')
		i++
	}
	return sb.String(), cues
}

func endsWideCtx(s string) bool {
	r, _ := utf8.DecodeLastRuneInString(s)
	return r != 0 && isWideCtx(r)
}

func lastVisibleByte(s string) byte {
	if s == "" {
		return 0
	}
	return s[len(s)-1]
}
