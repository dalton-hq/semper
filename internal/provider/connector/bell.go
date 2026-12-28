package connector

import "sync"

// Bell tells the programs on this computer that wait for a bot's words that
// some came (DECISIONS 353). It carries no words: who hears it asks Semper
// for them. A nil Bell rings for nobody.
type Bell struct {
	mu   sync.Mutex
	subs map[string]map[*Ear]bool
	// onChange hears that a bot has its first listener, or lost its last.
	onChange func()
}

// Ear is one program's place at the bell.
type Ear struct {
	// C gets a value when words came. Rings that pile up are one.
	C chan struct{}
	// listens: the program stays to act on what comes, as opposed to one
	// that waits for one answer.
	listens bool
	// id is the program's own, "" when it does not say.
	id string
}

// NewBell returns a bell. onChange may be nil.
func NewBell(onChange func()) *Bell {
	if onChange == nil {
		onChange = func() {}
	}
	return &Bell{subs: map[string]map[*Ear]bool{}, onChange: onChange}
}

// Hear adds a program at a bot's bell until done is called.
func (b *Bell) Hear(bot string, listens bool) (ear *Ear, done func()) {
	ear, done, _ = b.HearAs(bot, "", listens)
	return ear, done
}

// HearAs is Hear for a program that means to be a bot's one listener, by an
// id of its own. ok is false while another is.
func (b *Bell) HearAs(bot, id string, listens bool) (ear *Ear, done func(), ok bool) {
	ear = &Ear{C: make(chan struct{}, 1), listens: listens, id: id}
	b.mu.Lock()
	if id != "" && listens {
		for e := range b.subs[bot] {
			if e.listens && e.id != "" && e.id != id {
				b.mu.Unlock()
				return nil, func() {}, false
			}
		}
	}
	before := b.listening(bot)
	if b.subs[bot] == nil {
		b.subs[bot] = map[*Ear]bool{}
	}
	b.subs[bot][ear] = true
	changed := before != b.listening(bot)
	b.mu.Unlock()
	if changed {
		b.onChange()
	}
	var once sync.Once
	return ear, func() {
		once.Do(func() {
			b.mu.Lock()
			before := b.listening(bot)
			delete(b.subs[bot], ear)
			if len(b.subs[bot]) == 0 {
				delete(b.subs, bot)
			}
			changed := before != b.listening(bot)
			b.mu.Unlock()
			if changed {
				b.onChange()
			}
		})
	}, true
}

func (b *Bell) listening(bot string) bool {
	for e := range b.subs[bot] {
		if e.listens {
			return true
		}
	}
	return false
}

// Listening reports whether a program stays to act on the bot's words now.
func (b *Bell) Listening(bot string) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.listening(bot)
}

// Ring tells every program at the bot's bell that words came.
func (b *Bell) Ring(bot string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for e := range b.subs[bot] {
		select {
		case e.C <- struct{}{}:
		default:
		}
	}
}
