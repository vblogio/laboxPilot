package audit

import (
	"path/filepath"
	"testing"
)

func TestFollow(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.jsonl")
	l, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	write(t, l, "exec")
	snap, ch, stop, err := l.Follow(4)
	if err != nil || len(snap) != 1 || snap[0].Tool != "exec" {
		t.Fatalf("instantané = %+v, err=%v", snap, err)
	}
	write(t, l, "read_file")
	if ev := <-ch; ev.Tool != "read_file" || ev.Time.IsZero() {
		t.Fatalf("événement suivi = %+v", ev)
	}
	stop()
	if _, ok := <-ch; ok {
		t.Fatal("canal encore ouvert après stop")
	}
	stop()                  // idempotent
	write(t, l, "list_dir") // plus d'abonné : rien ne bloque
}

func TestFollowSlowSubscriberDropped(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "a.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, ch, stop, _ := l.Follow(1)
	defer stop()
	write(t, l, "exec")
	write(t, l, "exec") // tampon plein : l'abonné est décroché, Append ne bloque pas
	<-ch
	if _, ok := <-ch; ok {
		t.Fatal("l'abonné en retard devrait être décroché")
	}
}

func TestStopFollowers(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "a.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, ch, stop, _ := l.Follow(1)
	l.StopFollowers()
	if _, ok := <-ch; ok {
		t.Fatal("canal encore ouvert")
	}
	stop()
}
