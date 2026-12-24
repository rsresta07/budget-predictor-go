package cashew

import (
	"database/sql"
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
			date_created INTEGER, income INTEGER, paid INTEGER, type INTEGER, period_length INTEGER, reoccurrence INTEGER, objective_fk TEXT)`,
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
	r := d.Build(now)
	if len(r.Months) != 1 || r.Months[0].BS.Label() != "Poush 2083" {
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
	if left := m.Start + 30000 - 450 - 5000; math.Abs(left-free) > 0.01 {
		t.Fatalf("left %v must equal the money really there %v", left, free)
	}
	if r.LentOut != 700 || r.Unpaid != 1 {
		t.Fatalf("lent %v unpaid %v", r.LentOut, r.Unpaid)
	}
	if len(r.Recurring) != 1 || r.Recurring[0].Frequency != "quarterly" || r.Recurring[0].Name != "Bills" {
		t.Fatalf("recurring: %+v", r.Recurring)
	}
}

func TestMonthsFollowNepalTime(t *testing.T) {
	// 15 Dec 2026 19:00 UTC is already 16 Dec, the 1st of Poush, in Nepal.
	at := time.Date(2026, 12, 15, 19, 0, 0, 0, time.UTC)
	d, err := Read(fixture(t, add("1", "Tea", -20, "1", "2", "c", at, "")), npt)
	if err != nil {
		t.Fatal(err)
	}
	r := d.Build(at.AddDate(0, 0, 5).In(npt))
	if got := r.Months[0].BS.Label(); got != "Poush 2083" {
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
	r := d.Build(time.Now().In(npt))
	for _, m := range r.Months {
		left, free := m.Start, 0.0
		for _, x := range m.Incomes {
			left += x.Amount
		}
		for _, x := range append(append([]Row{}, m.Expenses...), m.Deposits...) {
			left -= x.Amount
		}
		for _, a := range m.Accounts {
			free += a.Amount
		}
		t.Logf("%-14s start %8.0f in %7.0f spent %7.0f saved %7.0f left %8.2f", m.BS.Label(), m.Start, sum(m.Incomes), sum(m.Expenses), sum(m.Deposits), left)
		if math.Abs(left-free) > 0.05 {
			t.Errorf("%s: left %.2f but accounts hold %.2f", m.BS.Label(), left, free)
		}
	}
	last := r.Months[len(r.Months)-1]
	t.Logf("accounts %+v\ngoals %d recurring %+v limits %d budget %v lent %v transfers %d unpaid %d", last.Accounts, len(r.Goals), r.Recurring, len(r.Limits), r.Budget, r.LentOut, r.Transfers, r.Unpaid)
	for _, g := range r.Goals {
		t.Logf("goal %s %.2f / %.0f", g.Name, g.Collected, g.Target)
	}
}

func sum(rs []Row) (s float64) {
	for _, r := range rs {
		s += r.Amount
	}
	return
}
