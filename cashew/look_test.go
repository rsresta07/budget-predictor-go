package cashew

import "testing"

func TestLook(t *testing.T) {
	d := &Data{categories: map[string]category{
		"1": {ID: "1", Name: "Bills", Color: "0xff4caf50", Icon: "bills.png"},
		"2": {ID: "2", Name: "Phone", Parent: "1", Icon: "smartphone.png"},
		"3": {ID: "3", Name: "Odd", Color: "red", Icon: "unknown.png", Emoji: "🦄"},
	}}
	for _, c := range []struct{ cat, sub, icon, color string }{
		{"1", "", "🧾", "#4caf50"},
		{"1", "2", "📱", "#4caf50"}, // no colour of its own: the parent's
		{"3", "", "🦄", ""},
		{"gone", "", "", ""},
	} {
		if icon, color := d.look(txn{Category: c.cat, Sub: c.sub}); icon != c.icon || color != c.color {
			t.Errorf("%s/%s: got %q %q", c.cat, c.sub, icon, color)
		}
	}
}
