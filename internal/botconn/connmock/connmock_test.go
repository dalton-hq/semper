package connmock

import "testing"

func TestOnlyOnThisComputer(t *testing.T) {
	for _, o := range []Options{{Addr: "0.0.0.0:0"}, {Addr: ":0"}, {Addr: "192.0.2.1:0"}, {Mode: SignIn, AuthAddr: "0.0.0.0:0"}} {
		if s, err := New(o); err == nil {
			s.Close()
			t.Errorf("%+v: it listens for the network", o)
		}
	}
	s, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
}
