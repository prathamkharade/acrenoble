import 'dart:typed_data';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/utils/save_file.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/adaptive_fab.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../data/ledger_repository.dart';
import 'books_widgets.dart';
import 'journal.dart';

/// Money → Books (M13-B1): reports (trial balance, profit and loss, balance sheet, cash and bank book), the
/// journal (every posted entry; manual journals added here), the chart of accounts and fiscal periods.
/// Needs ledger.view and see_money.
class BooksPage extends ConsumerStatefulWidget {
  const BooksPage({super.key});

  @override
  ConsumerState<BooksPage> createState() => _BooksPageState();
}

enum _Tab { reports, journal, accounts, periods }

class _BooksPageState extends ConsumerState<BooksPage> with SingleTickerProviderStateMixin {
  late final TabController _tc = TabController(length: _Tab.values.length, vsync: this)
    ..addListener(() => setState(() {}));
  String _from = ymd(fyStart(DateTime.now()));
  String _to = ymd(DateTime.now());

  @override
  void dispose() {
    _tc.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final tab = _Tab.values[_tc.index];
    final fab = switch (tab) {
      _Tab.journal when ref.watch(canProvider('ledger.create')) => AdaptiveFab(
        key: const Key('books-add-journal'),
        onPressed: () async {
          if (await showJournalForm(context, ref)) ref.invalidate(journalListProvider);
        },
        icon: Icons.post_add,
        label: l.bk_newJournal,
      ),
      _Tab.accounts when ref.watch(canProvider('ledger.edit')) => AdaptiveFab(
        key: const Key('books-add-account'),
        onPressed: () => _accountDialog(context, ref, null),
        icon: Icons.add,
        label: l.bk_addAccount,
      ),
      _Tab.periods when ref.watch(canProvider('ledger.edit')) => AdaptiveFab(
        key: const Key('books-add-period'),
        onPressed: () => _periodDialog(context, ref),
        icon: Icons.add,
        label: l.bk_addPeriod,
      ),
      _ => null,
    };
    return Scaffold(
      appBar: AppBar(
        title: Text(l.bk_books),
        actions: [
          PopupMenuButton<String>(
            key: const Key('books-menu'),
            onSelected: (v) => v == 'repair' ? _repair() : _export(v),
            itemBuilder: (_) => [
              if (ref.watch(canProvider('ledger.export'))) ...[
                PopupMenuItem(value: 'csv', child: Text(l.bk_exportCsv)),
                PopupMenuItem(value: 'tally', child: Text(l.bk_exportTally)),
              ],
              if (ref.watch(canProvider('ledger.edit'))) PopupMenuItem(value: 'repair', child: Text(l.bk_repair)),
            ],
          ),
        ],
        bottom: TabBar(
          controller: _tc,
          isScrollable: true,
          tabs: [
            Tab(key: const Key('books-tab-reports'), text: l.bk_reports),
            Tab(key: const Key('books-tab-journal'), text: l.bk_journal),
            Tab(key: const Key('books-tab-accounts'), text: l.bk_accounts),
            Tab(key: const Key('books-tab-periods'), text: l.bk_periods),
          ],
        ),
      ),
      floatingActionButton: fab,
      body: TabBarView(
        controller: _tc,
        children: [
          _Reports(
            from: _from,
            to: _to,
            onRange: (f, t) => setState(() {
              _from = f;
              _to = t;
            }),
          ),
          const JournalList(),
          const _Accounts(),
          const _Periods(),
        ],
      ),
    );
  }

  Future<void> _export(String format) async {
    final l = AppLocalizations.of(context);
    try {
      final bytes = await ref.read(ledgerRepositoryProvider).export(format, _from, _to);
      final name = 'books_${_from}_$_to.${format == 'csv' ? 'csv' : 'xml'}';
      final where = await saveFile(Uint8List.fromList(bytes), name, format == 'csv' ? 'text/csv' : 'application/xml');
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.bk_savedTo(where))));
    } catch (e) {
      if (mounted) showBookError(context, e);
    }
  }

  Future<void> _repair() async {
    final l = AppLocalizations.of(context);
    try {
      final n = await ref.read(ledgerRepositoryProvider).backfill();
      ref.invalidate(ledgerReportProvider);
      ref.invalidate(ledgerAccountsProvider);
      ref.invalidate(journalListProvider);
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.bk_repaired(n))));
    } catch (e) {
      if (mounted) showBookError(context, e);
    }
  }
}

// ---- reports ------------------------------------------------------------------

enum _Report { trial, pl, bs, cash }

class _Reports extends ConsumerStatefulWidget {
  const _Reports({required this.from, required this.to, required this.onRange});
  final String from, to;
  final void Function(String from, String to) onRange;

  @override
  ConsumerState<_Reports> createState() => _ReportsState();
}

class _ReportsState extends ConsumerState<_Reports> {
  _Report _r = _Report.trial;

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final ranged = _r == _Report.pl || _r == _Report.cash;
    final key = (
      name: switch (_r) {
        _Report.trial => 'trial-balance',
        _Report.pl => 'profit-loss',
        _Report.bs => 'balance-sheet',
        _Report.cash => 'cash-book',
      },
      from: ranged ? widget.from : null,
      to: widget.to,
    );
    final data = ref.watch(ledgerReportProvider(key));
    return ContentWidth(
      child: RefreshIndicator(
        onRefresh: () => ref.refresh(ledgerReportProvider(key).future),
        child: ListView(
          padding: const EdgeInsets.only(bottom: 96),
          children: [
            Padding(
              padding: const EdgeInsets.all(Tokens.md),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  DropdownButton<_Report>(
                    key: const Key('books-report'),
                    isExpanded: true,
                    value: _r,
                    onChanged: (v) => setState(() => _r = v ?? _r),
                    items: [
                      DropdownMenuItem(
                        key: const Key('report-trial'),
                        value: _Report.trial,
                        child: Text(l.bk_trialBalance),
                      ),
                      DropdownMenuItem(key: const Key('report-pl'), value: _Report.pl, child: Text(l.bk_profitLoss)),
                      DropdownMenuItem(key: const Key('report-bs'), value: _Report.bs, child: Text(l.bk_balanceSheet)),
                      DropdownMenuItem(key: const Key('report-cash'), value: _Report.cash, child: Text(l.bk_cashBook)),
                    ],
                  ),
                  const SizedBox(height: Tokens.sm),
                  Wrap(
                    spacing: Tokens.sm,
                    runSpacing: Tokens.sm,
                    children: [
                      if (ranged)
                        DateButton(label: l.bk_from, value: widget.from, onPicked: (v) => widget.onRange(v, widget.to)),
                      DateButton(
                        label: ranged ? l.bk_to : l.bk_asOf,
                        value: widget.to,
                        onPicked: (v) => widget.onRange(widget.from, v),
                      ),
                    ],
                  ),
                ],
              ),
            ),
            data.when(
              loading: () => const Padding(
                padding: EdgeInsets.all(Tokens.xl),
                child: Center(child: CircularProgressIndicator()),
              ),
              error: (e, _) => Padding(padding: const EdgeInsets.all(Tokens.md), child: Text(bookError(l, e))),
              data: (j) => switch (_r) {
                _Report.trial => _trial(context, j),
                _Report.pl => _pl(context, j),
                _Report.bs => _bs(context, j),
                _Report.cash => _cash(context, j),
              },
            ),
          ],
        ),
      ),
    );
  }

  void _open(Json a) => context.push(
    '/money/books/account/${a['account_id']}?from=${widget.from}&to=${widget.to}&name=${Uri.encodeComponent('${a['code']} ${a['name']}')}',
  );

  Widget _diff(BuildContext context, num diff) {
    final l = AppLocalizations.of(context);
    final ok = diff.abs() < 0.005;
    return ListTile(
      key: const Key('books-difference'),
      leading: Icon(ok ? Icons.check_circle_outline : Icons.error_outline),
      title: Text(ok ? l.bk_balanced : l.bk_difference(bookMoney(ref, context, diff))),
    );
  }

  Widget _trial(BuildContext context, Json j) {
    final l = AppLocalizations.of(context);
    final rows = rowsOf(j['rows']);
    return Column(
      children: [
        for (final r in rows)
          AmountRow(
            key: Key('tb-${r['code']}'),
            label: '${r['code']} · ${r['name']}',
            sub: (r['closing_debit'] as num) > 0 ? l.bk_debit : l.bk_credit,
            amount: (r['closing_debit'] as num) > 0 ? r['closing_debit'] as num : r['closing_credit'] as num,
            onTap: () => _open(r),
          ),
        const Divider(),
        AmountRow(label: '${l.total} · ${l.bk_debit}', amount: j['total_debit'] as num, strong: true),
        AmountRow(label: '${l.total} · ${l.bk_credit}', amount: j['total_credit'] as num, strong: true),
        _diff(context, j['difference'] as num),
      ],
    );
  }

  List<Widget> _section(String title, Object? rows) => [
    ReportHeading(title),
    for (final r in rowsOf(rows))
      AmountRow(label: '${r['code']} · ${r['name']}', amount: r['balance'] as num, onTap: () => _open(r)),
  ];

  Widget _pl(BuildContext context, Json j) {
    final l = AppLocalizations.of(context);
    final net = j['net_profit'] as num;
    return Column(
      children: [
        ..._section(l.bk_income, j['income']),
        AmountRow(label: '${l.total} · ${l.bk_income}', amount: j['total_income'] as num, strong: true),
        ..._section(l.bk_expenses, j['expenses']),
        AmountRow(label: '${l.total} · ${l.bk_expenses}', amount: j['total_expenses'] as num, strong: true),
        const Divider(),
        AmountRow(
          key: const Key('books-net'),
          label: net >= 0 ? l.bk_netProfit : l.bk_netLoss,
          amount: net.abs(),
          strong: true,
        ),
      ],
    );
  }

  Widget _bs(BuildContext context, Json j) {
    final l = AppLocalizations.of(context);
    return Column(
      children: [
        ..._section(l.bk_assets, j['assets']),
        AmountRow(label: '${l.total} · ${l.bk_assets}', amount: j['total_assets'] as num, strong: true),
        ..._section(l.bk_liabilities, j['liabilities']),
        AmountRow(label: '${l.total} · ${l.bk_liabilities}', amount: j['total_liabilities'] as num, strong: true),
        ..._section(l.bk_equity, j['equity']),
        AmountRow(label: l.bk_profitToDate, amount: j['profit_to_date'] as num),
        AmountRow(label: '${l.total} · ${l.bk_equity}', amount: j['total_equity'] as num, strong: true),
        _diff(context, j['difference'] as num),
      ],
    );
  }

  Widget _cash(BuildContext context, Json j) {
    final l = AppLocalizations.of(context);
    return Column(
      children: [
        for (final b in rowsOf(j['books']))
          Card(
            margin: const EdgeInsets.all(Tokens.sm),
            child: Column(
              children: [
                AmountRow(
                  label: '${(b['account'] as Map<String, dynamic>)['name']}',
                  sub: l.bk_opening,
                  amount: b['opening'] as num,
                  strong: true,
                  onTap: () => _open((b['account'] as Map<String, dynamic>)),
                ),
                for (final x in rowsOf(b['lines']).take(200))
                  AmountRow(
                    label: '${x['date']} · ${x['narration']}',
                    sub: [
                      x['no'],
                      if (x['party_name'] != null) x['party_name'],
                      if ((x['debit'] as num) > 0)
                        '${l.bk_debit} ${bookMoney(ref, context, x['debit'] as num)}'
                      else
                        '${l.bk_credit} ${bookMoney(ref, context, x['credit'] as num)}',
                    ].join(' · '),
                    amount: x['balance'] as num,
                  ),
                AmountRow(label: l.bk_closing, amount: b['closing'] as num, strong: true),
              ],
            ),
          ),
      ],
    );
  }
}

// ---- accounts -----------------------------------------------------------------

class _Accounts extends ConsumerWidget {
  const _Accounts();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final data = ref.watch(ledgerAccountsProvider);
    return ContentWidth(
      child: data.when(
        loading: () => const Center(child: CircularProgressIndicator()),
        error: (e, _) => EmptyState(icon: Icons.cloud_off, title: bookError(l, e)),
        data: (items) {
          final types = ['asset', 'liability', 'equity', 'income', 'expense'];
          return RefreshIndicator(
            onRefresh: () => ref.refresh(ledgerAccountsProvider.future),
            child: ListView(
              padding: const EdgeInsets.only(bottom: 96),
              children: [
                for (final t in types) ...[
                  ReportHeading(accountTypeLabel(l, t)),
                  for (final a in items.where((a) => a['type'] == t))
                    AmountRow(
                      key: Key('account-${a['code']}'),
                      label: '${a['code']} · ${a['name']}',
                      sub: [
                        if (a['system_key'] != null) l.bk_systemAccount,
                        if (a['active'] != true) l.bk_inactive,
                      ].join(' · ').ifEmptyNull,
                      amount: a['balance'] as num,
                      onTap: () => _accountActions(context, ref, a),
                    ),
                ],
              ],
            ),
          );
        },
      ),
    );
  }
}

Future<void> _accountActions(BuildContext context, WidgetRef ref, Json a) async {
  final l = AppLocalizations.of(context);
  final canEdit = ref.read(canProvider('ledger.edit'));
  final v = await showModalBottomSheet<String>(
    context: context,
    builder: (c) => SafeArea(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          ListTile(
            key: const Key('account-entries'),
            leading: const Icon(Icons.list_alt),
            title: Text(l.bk_viewLedger),
            onTap: () => Navigator.pop(c, 'ledger'),
          ),
          if (canEdit)
            ListTile(
              key: const Key('account-edit'),
              leading: const Icon(Icons.edit_outlined),
              title: Text(l.bk_editAccount),
              onTap: () => Navigator.pop(c, 'edit'),
            ),
          if (canEdit && a['system_key'] == null)
            ListTile(
              key: const Key('account-delete'),
              leading: const Icon(Icons.delete_outline),
              title: Text(l.delete),
              onTap: () => Navigator.pop(c, 'delete'),
            ),
        ],
      ),
    ),
  );
  if (!context.mounted || v == null) return;
  switch (v) {
    case 'ledger':
      final now = DateTime.now();
      await context.push(
        '/money/books/account/${a['id']}?from=${ymd(fyStart(now))}&to=${ymd(now)}&name=${Uri.encodeComponent('${a['code']} ${a['name']}')}',
      );
    case 'edit':
      await _accountDialog(context, ref, a);
    case 'delete':
      try {
        await ref.read(ledgerRepositoryProvider).deleteAccount(a['id'] as String);
        ref.invalidate(ledgerAccountsProvider);
      } catch (e) {
        if (context.mounted) showBookError(context, e);
      }
  }
}

/// Add or edit an account. A system account keeps its type and stays in use.
Future<void> _accountDialog(BuildContext context, WidgetRef ref, Json? a) async {
  final l = AppLocalizations.of(context);
  final code = TextEditingController(text: a?['code'] as String? ?? '');
  final name = TextEditingController(text: a?['name'] as String? ?? '');
  var type = a?['type'] as String? ?? 'expense';
  var active = a?['active'] as bool? ?? true;
  final system = a?['system_key'] != null;
  String? err;
  final ok = await showDialog<bool>(
    context: context,
    builder: (c) => StatefulBuilder(
      builder: (c, set) => AlertDialog(
        title: Text(a == null ? l.bk_addAccount : l.bk_editAccount),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            TextField(
              key: const Key('account-code'),
              controller: code,
              decoration: InputDecoration(labelText: l.bk_accountCode),
            ),
            TextField(
              key: const Key('account-name'),
              controller: name,
              decoration: InputDecoration(labelText: l.bk_accountName),
            ),
            const SizedBox(height: Tokens.sm),
            DropdownButtonFormField<String>(
              key: const Key('account-type'),
              isExpanded: true,
              initialValue: type,
              decoration: InputDecoration(labelText: l.bk_accountType),
              items: [
                for (final t in ['asset', 'liability', 'equity', 'income', 'expense'])
                  DropdownMenuItem(value: t, child: Text(accountTypeLabel(l, t))),
              ],
              onChanged: system ? null : (v) => set(() => type = v ?? type),
            ),
            if (a != null && !system)
              SwitchListTile(
                contentPadding: EdgeInsets.zero,
                title: Text(l.bk_inUse),
                value: active,
                onChanged: (v) => set(() => active = v),
              ),
            if (system)
              Padding(
                padding: const EdgeInsets.only(top: Tokens.sm),
                child: Text(l.bk_systemAccount),
              ),
            if (err != null)
              Padding(
                padding: const EdgeInsets.only(top: Tokens.sm),
                child: Text(err!),
              ),
          ],
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(c, false), child: Text(l.cancel)),
          FilledButton(
            key: const Key('account-save'),
            onPressed: () async {
              final repo = ref.read(ledgerRepositoryProvider);
              try {
                if (a == null) {
                  await repo.createAccount({'code': code.text.trim(), 'name': name.text.trim(), 'type': type});
                } else {
                  await repo.updateAccount(a['id'] as String, {
                    'code': code.text.trim(),
                    'name': name.text.trim(),
                    if (!system && type != a['type']) 'type': type,
                    if (!system && active != a['active']) 'active': active,
                    'version': a['version'],
                  });
                }
                if (c.mounted) Navigator.pop(c, true);
              } catch (e) {
                set(() => err = bookError(l, e));
              }
            },
            child: Text(l.save),
          ),
        ],
      ),
    ),
  );
  if (ok == true) ref.invalidate(ledgerAccountsProvider);
}

// ---- periods ------------------------------------------------------------------

class _Periods extends ConsumerWidget {
  const _Periods();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final data = ref.watch(ledgerPeriodsProvider);
    final canLock = ref.watch(canProvider('ledger.approve'));
    final canEdit = ref.watch(canProvider('ledger.edit'));
    return ContentWidth(
      child: data.when(
        loading: () => const Center(child: CircularProgressIndicator()),
        error: (e, _) => EmptyState(icon: Icons.cloud_off, title: bookError(l, e)),
        data: (items) => items.isEmpty
            ? EmptyState(icon: Icons.event_note_outlined, title: l.bk_noPeriods)
            : ListView(
                padding: const EdgeInsets.only(bottom: 96),
                children: [
                  for (final p in items)
                    Card(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.stretch,
                        children: [
                          ListTile(
                            key: Key('period-${p['name']}'),
                            leading: Icon(p['locked_at'] != null ? Icons.lock_outline : Icons.lock_open),
                            title: Text('${p['name']}'),
                            subtitle: Text(
                              [
                                '${p['from_on']} – ${p['to_on']}',
                                if (p['locked_at'] != null)
                                  l.bk_locked('${p['locked_at']}'.substring(0, 10))
                                else
                                  l.bk_open,
                              ].join(' · '),
                            ),
                          ),
                          // actions under the dates: beside them they do not fit a small phone with large text
                          OverflowBar(
                            alignment: MainAxisAlignment.end,
                            children: [
                              if (canLock)
                                TextButton(
                                  key: Key('period-lock-${p['name']}'),
                                  onPressed: () => _lock(context, ref, p),
                                  child: Text(p['locked_at'] != null ? l.bk_unlock : l.bk_lock),
                                ),
                              if (canEdit && p['locked_at'] == null)
                                IconButton(
                                  tooltip: l.delete,
                                  icon: const Icon(Icons.delete_outline),
                                  onPressed: () async {
                                    try {
                                      await ref.read(ledgerRepositoryProvider).deletePeriod(p['id'] as String);
                                      ref.invalidate(ledgerPeriodsProvider);
                                    } catch (e) {
                                      if (context.mounted) showBookError(context, e);
                                    }
                                  },
                                ),
                            ],
                          ),
                        ],
                      ),
                    ),
                ],
              ),
      ),
    );
  }

  Future<void> _lock(BuildContext context, WidgetRef ref, Json p) async {
    final l = AppLocalizations.of(context);
    final lock = p['locked_at'] == null;
    if (lock) {
      final ok = await showDialog<bool>(
        context: context,
        builder: (c) => AlertDialog(
          content: Text(l.bk_lockQ),
          actions: [
            TextButton(onPressed: () => Navigator.pop(c, false), child: Text(l.cancel)),
            FilledButton(
              key: const Key('period-lock-confirm'),
              onPressed: () => Navigator.pop(c, true),
              child: Text(l.bk_lock),
            ),
          ],
        ),
      );
      if (ok != true) return;
    }
    try {
      await ref.read(ledgerRepositoryProvider).lockPeriod(p['id'] as String, lock);
      ref.invalidate(ledgerPeriodsProvider);
    } catch (e) {
      if (context.mounted) showBookError(context, e);
    }
  }
}

/// Add a period, prefilled with the current Indian financial year (April–March).
Future<void> _periodDialog(BuildContext context, WidgetRef ref) async {
  final l = AppLocalizations.of(context);
  final start = fyStart(DateTime.now());
  final name = TextEditingController(text: 'FY ${start.year}-${(start.year + 1) % 100}');
  var from = ymd(start);
  var to = ymd(DateTime(start.year + 1, 3, 31));
  String? err;
  final ok = await showDialog<bool>(
    context: context,
    builder: (c) => StatefulBuilder(
      builder: (c, set) => AlertDialog(
        title: Text(l.bk_addPeriod),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            TextField(
              key: const Key('period-name'),
              controller: name,
              decoration: InputDecoration(labelText: l.bk_periodName),
            ),
            const SizedBox(height: Tokens.sm),
            DateButton(label: l.bk_from, value: from, onPicked: (v) => set(() => from = v)),
            const SizedBox(height: Tokens.sm),
            DateButton(label: l.bk_to, value: to, onPicked: (v) => set(() => to = v)),
            if (err != null)
              Padding(
                padding: const EdgeInsets.only(top: Tokens.sm),
                child: Text(err!),
              ),
          ],
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(c, false), child: Text(l.cancel)),
          FilledButton(
            key: const Key('period-save'),
            onPressed: () async {
              try {
                await ref.read(ledgerRepositoryProvider).createPeriod({
                  'name': name.text.trim(),
                  'from_on': from,
                  'to_on': to,
                });
                if (c.mounted) Navigator.pop(c, true);
              } catch (e) {
                set(() => err = bookError(l, e));
              }
            },
            child: Text(l.save),
          ),
        ],
      ),
    ),
  );
  if (ok == true) ref.invalidate(ledgerPeriodsProvider);
}
