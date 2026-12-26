package cashew

import (
	"database/sql"
	"masanta-api/bs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

var npt = time.FixedZone("NPT", 5*3600+45*60)

// fixture builds a small Cashew-shaped database. It deliberately lacks columns newer versions have.
func fixture(t *testing.T, inserts ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "c.sqlite")
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, q := range append([]string{
		`CREATE TABLE wallets (wallet_pk TEXT, name TEXT, currency TEXT)`,
		`CREATE TABLE categories (category_pk TEXT, name TEXT, income INTEGER, main_category_pk TEXT)`,
		`CREATE TABLE objectives (objective_pk TEXT, type INTEGER, name TEXT, amount REAL, income INTEGER, archived INTEGER, wallet_fk TEXT)`,
		`CREATE TABLE transactions (transaction_pk TEXT, name TEXT, note TEXT, amount REAL, category_fk TEXT, sub_category_fk TEXT, wallet_fk TEXT,
			date_created INTEGER, income INTEGER, paid INTEGER, type INTEGER, period_length INTEGER, reoccurrence INTEGER, objective_fk TEXT,
			objective_loan_fk TEXT, paired_transaction_fk TEXT)`,
		`INSERT INTO wallets VALUES ('b','Bank','npr'),('c','Cash','npr')`,
		`INSERT INTO categories VALUES ('0','Balance Correction',0,NULL),('1','Dining',0,NULL),('2','Tea',0,'1'),('3','Income',1,NULL),('4','Bills',0,NULL)`,
	}, inserts...) {
		if _, err := conn.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	return path
}

func add(id, name string, amount float64, cat, sub, wallet string, at time.Time, extra string) string {
	inc := "0"
	if amount > 0 {
		inc = "1"
	}
	if extra == "" {
		extra = "1,NULL,NULL,NULL,NULL"
	}
	return `INSERT INTO transactions (transaction_pk,name,note,amount,category_fk,sub_category_fk,wallet_fk,date_created,income,paid,type,period_length,reoccurrence,objective_fk) VALUES ('` +
		id + `','` + name + `','',` + ftoa(amount) + `,'` + cat + `','` + sub + `','` + wallet + `',` + ftoa(float64(at.Unix())) + `,` + inc + `,` + extra + `)`
}

func ftoa(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func amount(rs []Row, name string) float64 {
	for _, r := range rs {
		if r.Name == name {
			return r.Amount
		}
	}
	return 0
}

func TestBuildSeparatesSpendingFromEverythingElse(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, npt) // 9 Poush 2083
	day := time.Date(2026, 12, 20, 9, 0, 0, 0, npt)
	path := fixture(t,
		`INSERT INTO objectives VALUES ('g',0,'Laptop',50000,1,0,'b')`,
		add("1", "Pay", 30000, "3", "", "b", day, ""),
		add("2", "Chiya", -50, "1", "2", "c", day, ""),
		add("3", "Lunch", -500, "1", "", "c", day, ""),
		add("4", "Refund", 100, "1", "", "c", day, ""),
		add("5", "To cash", -2000, "0", "", "b", day, ""),
		add("6", "From bank", 2000, "0", "", "c", day, ""),
		add("7", "Lent to R", -700, "1", "", "c", day, "1,3,NULL,NULL,NULL"),          // still owed
		add("8", "Lent to S", -900, "1", "", "c", day, "0,3,NULL,NULL,NULL"),          // settled
		add("9", "Goal", 5000, "0", "", "b", day, "1,NULL,NULL,NULL,'g'"),             // into the goal
		add("10", "Goal out", -5000, "0", "", "b", day, ""),                           // from free money
		add("11", "Fiber", -1200, "4", "", "b", day.AddDate(0, 2, 0), "0,1,3,3,NULL"), // next bill
	)
	d, err := Read(path, npt)
	if err != nil {
		t.Fatal(err)
	}
	r := d.Build(bs.Nepali, now)
	if len(r.Months) != 1 || r.Months[0].Month.Label() != "Poush 2083" {
		t.Fatalf("months: %+v", r.Months)
	}
	m := r.Months[0]
	if len(m.Expenses) != 2 || amount(m.Expenses, "Tea") != 50 || amount(m.Expenses, "Dining") != 400 {
		t.Fatalf("expenses: %+v", m.Expenses)
	}
	if amount(m.Incomes, "Income") != 30000 || len(m.Incomes) != 1 {
		t.Fatalf("incomes: %+v", m.Incomes)
	}
	if amount(m.Deposits, "Laptop") != 5000 || r.Goals[0].Collected != 5000 {
		t.Fatalf("goal: %+v %+v", m.Deposits, r.Goals)
	}
	var free float64
	for _, a := range m.Accounts {
		free += a.Amount
	}
	// Really there: 30000 - 50 - 500 + 100 - 700 lent = 28850, of which 5000 belongs to the goal.
	if free != 23850 {
		t.Fatalf("free money %v, accounts %+v", free, m.Accounts)
	}
	if left := m.Start + 30000 - 450 - 5000 - m.Lent; m.Lent != 700 || math.Abs(left-free) > 0.01 {
		t.Fatalf("left %v must equal the money really there %v", left, free)
	}
	if r.LentOut != 700 || r.Unpaid != 1 {
		t.Fatalf("lent %v unpaid %v", r.LentOut, r.Unpaid)
	}
	if len(r.Recurring) != 1 || r.Recurring[0].Frequency != "quarterly" || r.Recurring[0].Name != "Bills" {
		t.Fatalf("recurring: %+v", r.Recurring)
	}
}

func TestSuggestsSavingsAccounts(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, npt) // Poush 2083
	last := time.Date(2026, 12, 1, 9, 0, 0, 0, npt)  // Mangsir 2083
	day := time.Date(2026, 12, 20, 9, 0, 0, 0, npt)
	d, err := Read(fixture(t,
		`INSERT INTO wallets VALUES ('r','RD','npr')`,
		add("1", "Pay", 30000, "3", "", "b", last, ""),
		add("2", "To RD", -2000, "0", "", "b", last, ""),
		add("3", "From bank", 2000, "0", "", "r", last, ""),
		add("4", "To RD", -2000, "0", "", "b", day, ""),
		add("5", "From bank", 2000, "0", "", "r", day, ""),
		add("6", "Lunch", -500, "1", "", "b", day, ""),
		add("7", "Cash", -1000, "0", "", "b", day, ""),
		add("8", "Cash", 1000, "0", "", "c", day, ""), // one deposit is not a habit: Cash stays an account
	), npt)
	if err != nil {
		t.Fatal(err)
	}
	r := d.Build(bs.Nepali, now)
	if len(r.SavingsAccounts) != 1 || r.SavingsAccounts[0] != "RD" {
		t.Fatalf("savings accounts: %v", r.SavingsAccounts)
	}
	for _, a := range r.Months[1].Accounts {
		if want := map[string]float64{"Bank": 24500, "Cash": 1000, "RD": 4000}[a.Name]; a.Amount != want {
			t.Fatalf("%s holds %v, want %v", a.Name, a.Amount, want)
		}
	}
}

// Goals say where their money came from and is kept, and nothing Cashew holds is lost on the way.
func TestGoalsLoansAndTransfersArrive(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, npt)
	day := time.Date(2026, 12, 20, 9, 0, 0, 0, npt)
	link := func(id, column, to string) string {
		return `UPDATE transactions SET ` + column + ` = '` + to + `' WHERE transaction_pk = '` + id + `'`
	}
	d, err := Read(fixture(t,
		`INSERT INTO objectives VALUES ('g',0,'Emergency',9000,1,0,'b'),('l',1,'Bike',5000,1,0,'b')`,
		add("1", "Pay", 30000, "3", "", "b", day, ""),
		add("2", "Out", -1000, "0", "", "b", day, ""),
		add("3", "In", 1000, "0", "", "c", day, "1,NULL,NULL,NULL,'g'"),
		link("2", "paired_transaction_fk", "3"),
		add("4", "Saving out", -500, "0", "", "b", day, ""), // the same without a link
		add("5", "Saving", 500, "0", "", "c", day.Add(time.Hour), "1,NULL,NULL,NULL,'g'"),
		add("6", "Taxi", -250, "1", "", "c", day, "1,NULL,NULL,NULL,'g'"),
		add("7", "Ram lent", -300, "1", "", "b", day, "1,3,NULL,NULL,NULL"),
		add("8", "Sita borrowed", 80, "1", "", "b", day, "0,4,NULL,NULL,NULL"), // settled
		add("9", "Bike", 5000, "1", "", "b", day, ""), link("9", "objective_loan_fk", "l"),
		add("10", "Part", -2000, "1", "", "b", day.Add(time.Hour), ""), link("10", "objective_loan_fk", "l"),
		add("11", "Balancing", 7, "0", "", "b", day, ""),
	), npt)
	if err != nil {
		t.Fatal(err)
	}
	r := d.Build(bs.Nepali, now)
	m, g := r.Months[0], r.Goals[0]
	if g.Collected != 1250 || len(g.Places) != 1 || g.Places[0] != (Row{"Cash", 1250}) || amount(m.Deposits, "Emergency") != 1250 {
		t.Fatalf("goal %+v deposits %+v", g, m.Deposits)
	}
	if amount(m.Expenses, "Dining") != 250 || m.Lent != 300-3000 {
		t.Fatalf("spent %+v lent %v", m.Expenses, m.Lent)
	}
	if m.Start != 7 {
		t.Fatalf("only the corrected balance is not explained, but the month starts with %v", m.Start)
	}
	got := map[string]Transaction{}
	for _, x := range r.Transactions {
		got[x.ID] = x
	}
	for id, want := range map[string]Transaction{
		"3":  {Kind: "expense", Saving: true, Account: "Bank", Amount: 1000},
		"5":  {Kind: "expense", Saving: true, Account: "Bank", Amount: 500},
		"6":  {Kind: "expense", Account: "Cash", Goal: "Emergency", Amount: 250},
		"7":  {Kind: "lent", Name: "Ram", Account: "Bank", Amount: 300},
		"8":  {Kind: "borrowed", Name: "Sita", Account: "Bank", Amount: 80, Listed: true},
		"9":  {Kind: "borrowed", Name: "Bike", Account: "Bank", Amount: 5000},
		"10": {Kind: "borrowed", Name: "Bike", Account: "Bank", Amount: -2000},
		"11": {Kind: "transfer", ToAccount: "Bank", Amount: 7, Listed: true},
	} {
		x := got[id]
		if x.Kind != want.Kind || x.Saving != want.Saving || x.Account != want.Account || x.ToAccount != want.ToAccount || x.Goal != want.Goal || x.Amount != want.Amount || x.Listed != want.Listed || (want.Name != "" && x.Name != want.Name) {
			t.Errorf("entry %s: got %+v, want %+v", id, x, want)
		}
	}
}

func TestMonthsFollowNepalTime(t *testing.T) {
	// 15 Dec 2026 19:00 UTC is already 16 Dec, the 1st of Poush, in Nepal.
	at := time.Date(2026, 12, 15, 19, 0, 0, 0, time.UTC)
	d, err := Read(fixture(t, add("1", "Tea", -20, "1", "2", "c", at, "")), npt)
	if err != nil {
		t.Fatal(err)
	}
	r := d.Build(bs.Nepali, at.AddDate(0, 0, 5).In(npt))
	if got := r.Months[0].Month.Label(); got != "Poush 2083" {
		t.Fatalf("got %s", got)
	}
}

func TestRejectsOtherFiles(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.sql")
	if err := os.WriteFile(p, []byte("CREATE TABLE wallets (id INT);"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(p, npt); err != ErrNotCashew {
		t.Fatalf("text file: %v", err)
	}
	q := filepath.Join(t.TempDir(), "other.sqlite")
	conn, _ := sql.Open("sqlite", q)
	_, _ = conn.Exec(`CREATE TABLE notes (id INT)`)
	conn.Close()
	if _, err := Read(q, npt); err != ErrNotCashew {
		t.Fatalf("other database: %v", err)
	}
}

// TestRealBackup checks the balance rule on a real export when one is given:
// CASHEW_FILE=/path/to/export.sql go test ./cashew/
func TestRealBackup(t *testing.T) {
	path := os.Getenv("CASHEW_FILE")
	if path == "" {
		t.Skip("CASHEW_FILE not set")
	}
	d, err := Read(path, npt)
	if err != nil {
		t.Fatal(err)
	}
	r := d.Build(bs.Nepali, time.Now().In(npt))
	for _, m := range r.Months {
		left, free := m.Start, 0.0
		for _, x := range m.Incomes {
			left += x.Amount
		}
		for _, x := range append(append([]Row{}, m.Expenses...), m.Deposits...) {
			left -= x.Amount
		}
		left -= m.Lent
		for _, a := range m.Accounts {
			free += a.Amount
		}
		t.Logf("%-14s start %8.0f in %7.0f spent %7.0f saved %7.0f left %8.2f", m.Month.Label(), m.Start, sum(m.Incomes), sum(m.Expenses), sum(m.Deposits), left)
		if math.Abs(left-free) > 0.05 {
			t.Errorf("%s: left %.2f but accounts hold %.2f", m.Month.Label(), left, free)
		}
	}
	last := r.Months[len(r.Months)-1]
	t.Logf("accounts %+v\ngoals %d recurring %+v limits %d budget %v lent %v transfers %d unpaid %d", last.Accounts, len(r.Goals), r.Recurring, len(r.Limits), r.Budget, r.LentOut, r.Transfers, r.Unpaid)
	for _, g := range r.Goals {
		from := map[string]float64{}
		for _, x := range r.Transactions {
			if x.Saving && x.Category == g.Name && x.Amount > 0 {
				from[x.Account] += x.Amount
			}
		}
		t.Logf("goal %s %.2f / %.0f, kept in %v, from %v", g.Name, g.Collected, g.Target, g.Places, from)
	}
	kinds := map[string]int{}
	for _, x := range r.Transactions {
		kinds[x.Kind+map[bool]string{true: " (listed)"}[x.Listed]]++
	}
	t.Logf("%d entries: %v", len(r.Transactions), kinds)
}

func sum(rs []Row) (s float64) {
	for _, r := range rs {
		s += r.Amount
	}
	return
}

func TestBuildFollowsTheCalendar(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, npt)
	d, err := Read(fixture(t,
		add("1", "Pay", 30000, "3", "", "b", time.Date(2026, 11, 30, 9, 0, 0, 0, npt), ""), // both in Mangsir
		add("2", "Lunch", -500, "1", "", "b", time.Date(2026, 12, 2, 9, 0, 0, 0, npt), ""),
	), npt)
	if err != nil {
		t.Fatal(err)
	}
	r := d.Build(bs.English, now)
	if r.Calendar != bs.English || len(r.Months) != 2 || r.Months[0].Month.Label() != "November 2026" || r.Months[1].Month.Label() != "December 2026" {
		t.Fatalf("months: %+v", r.Months)
	}
	if amount(r.Months[0].Incomes, "Income") != 30000 || amount(r.Months[1].Expenses, "Dining") != 500 || r.Months[1].Start != 30000 {
		t.Fatalf("months: %+v", r.Months)
	}
	if n := len(d.Build(bs.Nepali, now).Months); n != 1 {
		t.Fatalf("%d Nepali months", n)
	}
}
