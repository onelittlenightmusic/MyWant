package server

import (
	"testing"
	"time"

	mywant "mywant/engine/core"
)

// What a message is given: the lessons sharing the most words with it, at
// least two pieces; kana-only pieces say nothing; teaching again under an id
// replaces it; forgetting lets it go.
func TestLessonsFor(t *testing.T) {
	c := &wantContextStore{dir: t.TempDir(), now: time.Now}
	mouth := &mywant.Want{Metadata: mywant.Metadata{ID: "want-mouth", Name: "chat-gem", Type: "character_chat"}}
	c.teach(mouth, "me", wantBondLesson{ID: "anim", Text: "GUI に動くものを足す前に、アニメーションの規約を読み、前後で負荷を測る"})
	c.teach(mouth, "me", wantBondLesson{ID: "tag", Text: "タグはパッチ番号を上げる。git fetch --tags で最新を見てから"})
	got := c.lessonsFor("want-mouth", "me", "盤面にアニメーションを足したい")
	if len(got) != 1 || got[0].ID != "anim" {
		t.Fatalf("animation: %+v", got)
	}
	if got := c.lessonsFor("want-mouth", "me", "それをしてください"); len(got) != 0 {
		t.Errorf("kana only picked %+v", got)
	}
	if got := c.lessonsFor("want-mouth", "me", "リリースのタグを付けて"); len(got) != 1 || got[0].ID != "tag" {
		t.Errorf("tag: %+v", got)
	}
	c.teach(mouth, "me", wantBondLesson{ID: "tag", Text: "タグは必ずパッチ番号"})
	if ls := c.lessons("want-mouth", "me"); len(ls) != 2 || ls[1].Text != "タグは必ずパッチ番号" {
		t.Errorf("taught again: %+v", ls)
	}
	if !c.forget("want-mouth", "me", "tag") || len(c.lessons("want-mouth", "me")) != 1 {
		t.Error("not forgotten")
	}
	if got := c.lessonsFor("want-mouth", "someone-else", "アニメーションを足す"); len(got) != 0 {
		t.Errorf("another person's bond gave %+v", got)
	}
}

// Counted again from the stories, what was taught stays: it is not in them.
func TestTaughtSurvivesRebuild(t *testing.T) {
	c := &wantContextStore{dir: t.TempDir(), now: time.Now}
	mouth := &mywant.Want{Metadata: mywant.Metadata{ID: "want-mouth", Name: "chat-gem", Type: "character_chat"}}
	c.teach(mouth, "me", wantBondLesson{ID: "anim", Text: "アニメーションの規約"})
	stories := t.TempDir()
	if err := c.fromStories(stories); err != nil {
		t.Fatal(err)
	}
	if ls := c.lessons("want-mouth", "me"); len(ls) != 1 {
		t.Fatalf("after rebuild: %+v", ls)
	}
}
