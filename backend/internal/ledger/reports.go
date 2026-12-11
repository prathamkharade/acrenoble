package ledger

import (
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/httpx"
)

// Reports read posted lines only. Natural balance: asset/expense = debit − credit, the others credit − debit.

type acctRow struct {
	ID      uuid.UUID `json:"account_id"`
	Code    string    `json:"code"`
	Name    string    `json:"name"`
	Type    string    `json:"type"`
	Key     *string   `json:"system_key"`
	Debit   float64   `json:"debit"`
	Credit  float64   `json:"credit"`
	Balance float64   `json:"balance"`
}

// dates reads ?from= and ?to= (YYYY-MM-DD). to defaults to the org's today; from to the first day of the
// Indian fiscal year (1 April) that contains to, when wantFrom.
func (m *Module) dates(c fiber.Ctx, wantFrom bool) (from, to string, err error) {
	to, from = c.Query("to"), c.Query("from")
	if to == "" {
		if err = m.d.DB.QueryRow(c, `SELECT org_today($1)::text`, httpx.OrgID(c)).Scan(&to); err != nil {
			return
		}
	}
	if !validDate(to) {
		return "", "", validation(map[string]string{"to": "invalid"})
	}
	if from == "" && wantFrom {
		t, _ := time.Parse("2006-01-02", to)
		y := t.Year()
		if t.Month() < time.April {
			y--
		}
		from = time.Date(y, time.April, 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
	}
	if wantFrom && (!validDate(from) || from > to) {
		return "", "", validation(map[string]string{"from": "invalid"})
	}
	return from, to, nil
}

// sums returns per-account totals of posted lines dated in [from, to] (from "" = since the start).
func (m *Module) sums(c fiber.Ctx, from, to string, types ...string) ([]acctRow, error) {
	var fromArg any
	if from != "" {
		fromArg = from
	}
	if len(types) == 0 {
		types = accountTypes
	}
	org := httpx.OrgID(c)
	if err := EnsureAccounts(c, m.d.DB, org); err != nil {
		return nil, err
	}
	rows, err := m.d.DB.Query(c, `SELECT a.id, a.code, a.name, a.type, a.system_key, coalesce(sum(l.debit), 0)::float8, coalesce(sum(l.credit), 0)::float8
		FROM accounts a
		JOIN journal_lines l ON l.account_id = a.id
		JOIN journal_entries e ON e.id = l.entry_id AND e.status = 'posted' AND e.date <= $2::date AND ($3::date IS NULL OR e.date >= $3::date)
		WHERE a.org_id = $1 AND a.type = ANY($4)
		GROUP BY a.id ORDER BY a.code`, org, to, fromArg, types)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (acctRow, error) {
		var x acctRow
		err := r.Scan(&x.ID, &x.Code, &x.Name, &x.Type, &x.Key, &x.Debit, &x.Credit)
		x.Debit, x.Credit = round2(x.Debit), round2(x.Credit)
		x.Balance = natural(x.Type, x.Debit, x.Credit)
		return x, err
	})
	if out == nil {
		out = []acctRow{}
	}
	return out, err
}

func natural(typ string, dr, cr float64) float64 {
	if typ == "asset" || typ == "expense" {
		return round2(dr - cr)
	}
	return round2(cr - dr)
}

// trialBalance: every account's closing balance at ?to, shown on its debit or credit side; the two totals
// must be equal (difference 0).
func (m *Module) trialBalance(c fiber.Ctx) error {
	_, to, err := m.dates(c, false)
	if err != nil {
		return err
	}
	rs, err := m.sums(c, "", to)
	if err != nil {
		return err
	}
	type row struct {
		acctRow
		Dr float64 `json:"closing_debit"`
		Cr float64 `json:"closing_credit"`
	}
	out := []row{}
	var td, tc float64
	for _, r := range rs {
		net := round2(r.Debit - r.Credit)
		if net == 0 {
			continue
		}
		x := row{acctRow: r}
		if net > 0 {
			x.Dr = net
		} else {
			x.Cr = -net
		}
		td += x.Dr
		tc += x.Cr
		out = append(out, x)
	}
	return c.JSON(fiber.Map{"to": to, "rows": out, "total_debit": round2(td), "total_credit": round2(tc), "difference": round2(td - tc)})
}

// profitLoss: income and expense movements in [from, to] and the net profit.
func (m *Module) profitLoss(c fiber.Ctx) error {
	from, to, err := m.dates(c, true)
	if err != nil {
		return err
	}
	rs, err := m.sums(c, from, to, "income", "expense")
	if err != nil {
		return err
	}
	income, expense := []acctRow{}, []acctRow{}
	var ti, te float64
	for _, r := range rs {
		if r.Balance == 0 {
			continue
		}
		if r.Type == "income" {
			income = append(income, r)
			ti += r.Balance
		} else {
			expense = append(expense, r)
			te += r.Balance
		}
	}
	return c.JSON(fiber.Map{"from": from, "to": to, "income": income, "expenses": expense,
		"total_income": round2(ti), "total_expenses": round2(te), "net_profit": round2(ti - te)})
}

// balanceSheet: assets = liabilities + equity at ?to, equity including the profit not yet closed to
// retained earnings.
func (m *Module) balanceSheet(c fiber.Ctx) error {
	_, to, err := m.dates(c, false)
	if err != nil {
		return err
	}
	rs, err := m.sums(c, "", to)
	if err != nil {
		return err
	}
	assets, liabilities, equity := []acctRow{}, []acctRow{}, []acctRow{}
	var ta, tl, tq, profit float64
	for _, r := range rs {
		switch r.Type {
		case "asset":
			if r.Balance != 0 {
				assets, ta = append(assets, r), ta+r.Balance
			}
		case "liability":
			if r.Balance != 0 {
				liabilities, tl = append(liabilities, r), tl+r.Balance
			}
		case "equity":
			if r.Balance != 0 {
				equity, tq = append(equity, r), tq+r.Balance
			}
		case "income":
			profit += r.Balance
		case "expense":
			profit -= r.Balance
		}
	}
	return c.JSON(fiber.Map{"to": to, "assets": assets, "liabilities": liabilities, "equity": equity,
		"profit_to_date": round2(profit), "total_assets": round2(ta), "total_liabilities": round2(tl),
		"total_equity": round2(tq + profit), "difference": round2(ta - tl - tq - profit)})
}

type ledgerLine struct {
	EntryID   uuid.UUID `json:"entry_id"`
	No        string    `json:"no"`
	Date      string    `json:"date"`
	Narration string    `json:"narration"`
	Source    string    `json:"source_entity"`
	SourceID  uuid.UUID `json:"source_id"`
	Debit     float64   `json:"debit"`
	Credit    float64   `json:"credit"`
	Balance   float64   `json:"balance"`
	PartyName *string   `json:"party_name"`
	Person    *string   `json:"person_name"`
}

const maxLedgerLines = 5000

// ledgerOf is one account's lines in [from, to] with the opening balance and a running balance.
func (m *Module) ledgerOf(c fiber.Ctx, id uuid.UUID, from, to string) (fiber.Map, error) {
	org := httpx.OrgID(c)
	var a acctRow
	err := m.d.DB.QueryRow(c, `SELECT a.id, a.code, a.name, a.type, a.system_key FROM accounts a WHERE a.id=$1 AND a.org_id=$2`, id, org).
		Scan(&a.ID, &a.Code, &a.Name, &a.Type, &a.Key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var odr, ocr float64
	if err := m.d.DB.QueryRow(c, `SELECT coalesce(sum(l.debit), 0)::float8, coalesce(sum(l.credit), 0)::float8 FROM journal_lines l
		JOIN journal_entries e ON e.id = l.entry_id WHERE l.account_id = $1 AND e.status = 'posted' AND e.date < $2::date`, id, from).Scan(&odr, &ocr); err != nil {
		return nil, err
	}
	opening := natural(a.Type, odr, ocr)
	rows, err := m.d.DB.Query(c, `SELECT e.id, e.no, e.date::text, e.narration, e.source_entity, e.source_id, l.debit::float8, l.credit::float8, pa.name, pe.name
		FROM journal_lines l JOIN journal_entries e ON e.id = l.entry_id
		LEFT JOIN parties pa ON pa.id = l.party_id LEFT JOIN people pe ON pe.id = l.person_id
		WHERE l.account_id = $1 AND e.status = 'posted' AND e.date BETWEEN $2::date AND $3::date
		ORDER BY e.date, e.no, l.sort LIMIT $4`, id, from, to, maxLedgerLines+1)
	if err != nil {
		return nil, err
	}
	lines, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ledgerLine, error) {
		var x ledgerLine
		return x, r.Scan(&x.EntryID, &x.No, &x.Date, &x.Narration, &x.Source, &x.SourceID, &x.Debit, &x.Credit, &x.PartyName, &x.Person)
	})
	if err != nil {
		return nil, err
	}
	truncated := len(lines) > maxLedgerLines
	if truncated {
		lines = lines[:maxLedgerLines]
	}
	bal, td, tc := opening, 0.0, 0.0
	for i := range lines {
		bal = round2(bal + natural(a.Type, lines[i].Debit, lines[i].Credit))
		lines[i].Balance = bal
		td += lines[i].Debit
		tc += lines[i].Credit
	}
	if lines == nil {
		lines = []ledgerLine{}
	}
	return fiber.Map{"account": a, "from": from, "to": to, "opening": opening, "lines": lines,
		"total_debit": round2(td), "total_credit": round2(tc), "closing": bal, "truncated": truncated}, nil
}

func (m *Module) accountLedger(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	from, to, err := m.dates(c, true)
	if err != nil {
		return err
	}
	out, err := m.ledgerOf(c, id, from, to)
	if err != nil {
		return err
	}
	return c.JSON(out)
}

// cashBook: the cash and the bank account ledgers side by side.
func (m *Module) cashBook(c fiber.Ctx) error {
	from, to, err := m.dates(c, true)
	if err != nil {
		return err
	}
	org := httpx.OrgID(c)
	if err := EnsureAccounts(c, m.d.DB, org); err != nil {
		return err
	}
	books := []fiber.Map{}
	for _, k := range []string{"cash", "bank"} {
		var id uuid.UUID
		if err := m.d.DB.QueryRow(c, `SELECT id FROM accounts WHERE org_id=$1 AND system_key=$2`, org, k).Scan(&id); err != nil {
			return err
		}
		b, err := m.ledgerOf(c, id, from, to)
		if err != nil {
			return err
		}
		books = append(books, b)
	}
	return c.JSON(fiber.Map{"from": from, "to": to, "books": books})
}

// ---- export ------------------------------------------------------------------

type exportLine struct {
	No, Date, Narration, Code, Name, Source string
	Party                                   *string
	Debit, Credit                           float64
	EntryID                                 uuid.UUID
}

// export: ?format=csv (one row per line) or tally (Tally-style XML vouchers to import into a Tally company
// whose ledgers carry the same names) for posted entries in [from, to].
func (m *Module) export(c fiber.Ctx) error {
	from, to, err := m.dates(c, true)
	if err != nil {
		return err
	}
	format := c.Query("format", "csv")
	if format != "csv" && format != "tally" {
		return validation(map[string]string{"format": "invalid"})
	}
	rows, err := m.d.DB.Query(c, `SELECT e.no, e.date::text, e.narration, a.code, a.name, e.source_entity, pa.name, l.debit::float8, l.credit::float8, e.id
		FROM journal_lines l JOIN journal_entries e ON e.id = l.entry_id JOIN accounts a ON a.id = l.account_id
		LEFT JOIN parties pa ON pa.id = l.party_id
		WHERE e.org_id = $1 AND e.status = 'posted' AND e.date BETWEEN $2::date AND $3::date
		ORDER BY e.date, e.no, l.sort LIMIT 200000`, httpx.OrgID(c), from, to)
	if err != nil {
		return err
	}
	lines, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (exportLine, error) {
		var x exportLine
		return x, r.Scan(&x.No, &x.Date, &x.Narration, &x.Code, &x.Name, &x.Source, &x.Party, &x.Debit, &x.Credit, &x.EntryID)
	})
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	name := "ledger_" + from + "_" + to
	if format == "csv" {
		w := csv.NewWriter(&buf)
		_ = w.Write([]string{"date", "entry_no", "narration", "account_code", "account_name", "party", "debit", "credit", "source"})
		for _, l := range lines {
			party := ""
			if l.Party != nil {
				party = *l.Party
			}
			_ = w.Write([]string{l.Date, l.No, safeCell(l.Narration), l.Code, safeCell(l.Name), safeCell(party),
				money(l.Debit), money(l.Credit), l.Source})
		}
		w.Flush()
		c.Set(fiber.HeaderContentType, "text/csv; charset=utf-8")
		c.Set(fiber.HeaderContentDisposition, `attachment; filename="`+name+`.csv"`)
		return c.Send(buf.Bytes())
	}
	buf.WriteString(xml.Header + "<ENVELOPE><HEADER><TALLYREQUEST>Import Data</TALLYREQUEST></HEADER><BODY><IMPORTDATA>" +
		"<REQUESTDESC><REPORTNAME>Vouchers</REPORTNAME></REQUESTDESC><REQUESTDATA>")
	for i := 0; i < len(lines); {
		j := i
		for j < len(lines) && lines[j].EntryID == lines[i].EntryID {
			j++
		}
		e := lines[i]
		d := e.Date[0:4] + e.Date[5:7] + e.Date[8:10]
		buf.WriteString(`<TALLYMESSAGE xmlns:UDF="TallyUDF"><VOUCHER VCHTYPE="Journal" ACTION="Create"><DATE>` + d +
			`</DATE><VOUCHERTYPENAME>Journal</VOUCHERTYPENAME><VOUCHERNUMBER>` + esc(e.No) + `</VOUCHERNUMBER><NARRATION>` + esc(e.Narration) + `</NARRATION>`)
		for _, l := range lines[i:j] {
			// Tally: a debit is a negative amount with ISDEEMEDPOSITIVE Yes
			amt, pos := l.Credit, "No"
			if l.Debit > 0 {
				amt, pos = -l.Debit, "Yes"
			}
			buf.WriteString(`<ALLLEDGERENTRIES.LIST><LEDGERNAME>` + esc(l.Name) + `</LEDGERNAME><ISDEEMEDPOSITIVE>` + pos +
				`</ISDEEMEDPOSITIVE><AMOUNT>` + money(amt) + `</AMOUNT></ALLLEDGERENTRIES.LIST>`)
		}
		buf.WriteString(`</VOUCHER></TALLYMESSAGE>`)
		i = j
	}
	buf.WriteString("</REQUESTDATA></IMPORTDATA></BODY></ENVELOPE>\n")
	c.Set(fiber.HeaderContentType, "application/xml; charset=utf-8")
	c.Set(fiber.HeaderContentDisposition, `attachment; filename="`+name+`.xml"`)
	return c.Send(buf.Bytes())
}

func money(x float64) string { return strconv.FormatFloat(round2(x), 'f', 2, 64) }

func esc(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// safeCell stops spreadsheet formula injection from user text.
func safeCell(s string) string {
	if s != "" && (s[0] == '=' || s[0] == '+' || s[0] == '-' || s[0] == '@') {
		return "'" + s
	}
	return s
}
