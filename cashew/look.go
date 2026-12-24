package cashew

import "strings"

// Cashew stores the file name of a picture. Those pictures belong to Cashew, so each one is matched to
// an emoji instead. Keys are parts of file names; the first match wins, so the specific ones come first.
var iconEmoji = []struct{ part, emoji string }{
	{"fast-food", "🍔"}, {"bubble-tea", "🧋"}, {"coffee", "☕"}, {"cutlery", "🍽️"}, {"organic-food", "🥬"}, {"sandwich", "🥪"},
	{"candy", "🍬"}, {"popcorn", "🍿"}, {"shopping", "🛍️"}, {"tram", "🚋"}, {"motor-bike", "🏍️"}, {"flat-tire", "🚌"},
	{"plane", "✈️"}, {"cash-bill", "💵"}, {"paper-bill", "🧾"}, {"bills", "🧾"}, {"bill", "🧾"}, {"gift", "🎁"},
	{"flower", "💅"}, {"briefcase", "💼"}, {"money-bag", "💰"}, {"dollar-coin", "🪙"}, {"coin", "🪙"}, {"bank", "🏦"},
	{"healthcare", "🩺"}, {"graduation", "🎓"}, {"open-book", "📖"}, {"book", "📖"}, {"investment", "📈"}, {"decrease", "📉"},
	{"smartphone", "📱"}, {"exchange", "🔁"}, {"charts", "📊"}, {"image", "🌐"}, {"car", "🚗"}, {"fuel", "⛽"}, {"gas", "⛽"},
	{"house", "🏠"}, {"home", "🏠"}, {"sport", "🏅"}, {"music", "🎵"}, {"movie", "🎬"}, {"dog", "🐶"}, {"cat", "🐱"}, {"baby", "🍼"},
}

// look is the icon and colour of the category an entry is shown under. A sub-category without its own
// colour takes its parent's, as in Cashew.
func (d *Data) look(t txn) (icon, color string) {
	main, sub := d.categories[t.Category], d.categories[t.Sub]
	if t.Sub == "" || clean(sub.Name) == "" {
		sub = main
	}
	if icon = emojiFor(sub); icon == "" {
		icon = emojiFor(main)
	}
	if color = hexColor(sub.Color); color == "" {
		color = hexColor(main.Color)
	}
	return icon, color
}

func emojiFor(c category) string {
	if e := strings.TrimSpace(c.Emoji); e != "" && len([]rune(e)) <= 8 {
		return e
	}
	file := strings.ToLower(c.Icon)
	for _, m := range iconEmoji {
		if strings.Contains(file, m.part) {
			return m.emoji
		}
	}
	return ""
}

// hexColor turns Flutter's "0xffRRGGBB" into "#rrggbb".
func hexColor(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) != 10 || !strings.HasPrefix(s, "0x") || strings.Trim(s[4:], "0123456789abcdef") != "" {
		return ""
	}
	return "#" + s[4:]
}

func (d *Data) walletName(id string) string {
	for _, w := range d.wallets {
		if w.ID == id {
			return clean(w.Name)
		}
	}
	return ""
}
