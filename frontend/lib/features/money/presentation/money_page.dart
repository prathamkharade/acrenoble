import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/pagination/paged.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/adaptive_fab.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../application/money_controllers.dart';
import '../data/money_repository.dart';
import 'money_widgets.dart';

const _people = (path: '/v1/people', person: null);
const _expenses = (path: '/v1/expenses', person: null);

final _expenseCategoriesProvider = FutureProvider.autoDispose.family<List<MoneyLookup>, String>(
  (ref, lang) => ref.read(moneyRepositoryProvider).lookups('expense_category', lang),
);

String _ymd(DateTime d) =>
    '${d.year.toString().padLeft(4, '0')}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';

/// Money tab: workers with their balance (tap → ledger with Give / Received / Pay wages),
/// the day's attendance roster, and expenses. Tabs the role cannot view are left out.
class MoneyPage extends ConsumerStatefulWidget {
  const MoneyPage({super.key});

  @override
  ConsumerState<MoneyPage> createState() => _MoneyPageState();
}

enum _Tab { workers, attendance, expenses }

class _MoneyPageState extends ConsumerState<MoneyPage> with TickerProviderStateMixin {
  TabController? _tc;
  List<_Tab> _tabs = const [];

  @override
  void dispose() {
    _tc?.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final tabs = [
      if (ref.watch(canProvider('people.view'))) _Tab.workers,
      if (ref.watch(canProvider('attendance.create'))) _Tab.attendance,
      if (ref.watch(canProvider('expenses.view'))) _Tab.expenses,
    ];
    if (_tc == null || tabs.length != _tabs.length) {
      _tc?.dispose();
      _tc = TabController(length: tabs.length, vsync: this)..addListener(() => setState(() {}));
      _tabs = tabs;
    }
    final current = tabs.isEmpty ? null : tabs[_tc!.index.clamp(0, tabs.length - 1)];
    final fab = switch (current) {
      _Tab.workers when ref.watch(canProvider('people.create')) =>
        AdaptiveFab(key: const Key('money-add-worker'), onPressed: _addWorker, icon: Icons.person_add_alt, label: l.addWorker),
      _Tab.expenses when ref.watch(canProvider('expenses.create')) =>
        AdaptiveFab(key: const Key('money-add-expense'), onPressed: _addExpense, icon: Icons.add, label: l.addExpense),
      _ => null,
    };
    return Scaffold(
      appBar: AppBar(
        title: Text(l.money),
        bottom: tabs.isEmpty
            ? null
            : TabBar(
                controller: _tc,
                tabs: [
                  for (final t in tabs)
                    Tab(
                      text: switch (t) {
                        _Tab.workers => l.workers,
                        _Tab.attendance => l.attendance,
                        _Tab.expenses => l.expenses,
                      },
                    ),
                ],
              ),
      ),
      floatingActionButton: fab,
      body: tabs.isEmpty
          ? EmptyState(icon: Icons.lock_outline, title: l.money)
          : TabBarView(
              controller: _tc,
              children: [
                for (final t in tabs)
                  switch (t) {
                    _Tab.workers => const _WorkersList(),
                    _Tab.attendance => const _AttendanceRoster(),
                    _Tab.expenses => const _ExpensesList(),
                  },
              ],
            ),
    );
  }

  Future<void> _addWorker() async {
    final l = AppLocalizations.of(context);
    final name = TextEditingController();
    final phone = TextEditingController();
    final wage = TextEditingController();
    var type = 'daily';
    final ok = await showDialog<bool>(
      context: context,
      builder: (dc) => StatefulBuilder(
        builder: (dc, set) => AlertDialog(
          title: Text(l.addWorker),
          scrollable: true,
          content: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              TextField(
                key: const Key('worker-name'),
                controller: name,
                autofocus: true,
                decoration: InputDecoration(labelText: l.name),
              ),
              DropdownButtonFormField<String>(
                initialValue: type,
                decoration: InputDecoration(labelText: l.workerType),
                items: const [
                  DropdownMenuItem(value: 'daily', child: Text('Daily')),
                  DropdownMenuItem(value: 'permanent', child: Text('Permanent')),
                  DropdownMenuItem(value: 'seasonal', child: Text('Seasonal')),
                  DropdownMenuItem(value: 'contract', child: Text('Contract')),
                  DropdownMenuItem(value: 'family', child: Text('Family')),
                ],
                onChanged: (v) => set(() => type = v ?? type),
              ),
              TextField(
                controller: phone,
                keyboardType: TextInputType.phone,
                decoration: InputDecoration(labelText: l.phoneOptional),
              ),
              if (ref.read(orgAccessProvider).value?.seeMoney ?? true)
                TextField(
                  key: const Key('worker-wage'),
                  controller: wage,
                  keyboardType: const TextInputType.numberWithOptions(decimal: true),
                  decoration: InputDecoration(labelText: l.dailyWage),
                ),
            ],
          ),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
            FilledButton(key: const Key('worker-save'), onPressed: () => Navigator.of(dc).pop(true), child: Text(l.save)),
          ],
        ),
      ),
    );
    if (ok != true || !mounted) return;
    final rate = double.tryParse(wage.text.trim());
    try {
      await ref.read(moneyRepositoryProvider).addWorker({
        'name': name.text.trim(),
        'type': type,
        if (phone.text.trim().isNotEmpty) 'phone': phone.text.trim(),
        if (rate != null) ...{'wage_type': 'daily', 'wage_rate': rate},
      });
      await ref.read(moneyListProvider(_people).notifier).refresh();
    } catch (e) {
      if (mounted) showMoneyError(context, e);
    }
  }

  Future<void> _addExpense() async {
    final l = AppLocalizations.of(context);
    final lang = Localizations.localeOf(context).languageCode;
    List<MoneyLookup> cats;
    try {
      cats = await ref.read(_expenseCategoriesProvider(lang).future);
    } catch (e) {
      if (mounted) showMoneyError(context, e);
      return;
    }
    if (!mounted) return;
    final body = await showAmountDialog(context, title: l.addExpense, categories: cats);
    if (body == null || !mounted) return;
    try {
      final row = await ref.read(moneyRepositoryProvider).expense(body);
      if (!mounted) return;
      if (row == null) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.savedOffline)));
      await ref.read(moneyListProvider(_expenses).notifier).refresh();
    } catch (e) {
      if (mounted) showMoneyError(context, e);
    }
  }
}

class _WorkersList extends ConsumerWidget {
  const _WorkersList();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final state = ref.watch(moneyListProvider(_people));
    final ctrl = ref.read(moneyListProvider(_people).notifier);
    return ContentWidth(
      child: PagedListView<MoneyRow>(
        state: state,
        onRefresh: ctrl.refresh,
        onLoadMore: ctrl.loadMore,
        header: SearchFilterBar(
          hint: l.search,
          onSearch: (q) => ctrl.setQuery(state.query.copyWith(q: q, sort: q.isEmpty ? 'name' : 'relevance')),
        ),
        empty: EmptyState(icon: Icons.groups_outlined, title: l.noWorkers),
        itemBuilder: (c, r) => Card(
          child: ListTile(
            key: Key('worker-${r.name}'),
            leading: const Icon(Icons.person_outline),
            title: Text(r.name),
            // Balance in the (wrapping) subtitle, not trailing: long amounts at large text fit on small phones.
            subtitle: Wrap(
              spacing: Tokens.sm,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: [
                Text(r.json['type'] as String? ?? ''),
                if (r.balance != null) BalanceChip(balance: r.balance!),
              ],
            ),
            onTap: () => context.go('/money/worker/${r.id}?name=${Uri.encodeComponent(r.name)}'),
          ),
        ),
      ),
    );
  }
}

/// One day's roster: every active worker with a status choice; saved in one request
/// (through the Outbox, so it works offline). Re-saving a day updates it.
class _AttendanceRoster extends ConsumerStatefulWidget {
  const _AttendanceRoster();

  @override
  ConsumerState<_AttendanceRoster> createState() => _AttendanceRosterState();
}

class _AttendanceRosterState extends ConsumerState<_AttendanceRoster> {
  DateTime _day = DateTime.now();
  final Map<String, String> _marks = {};
  List<MoneyRow>? _people;
  Object? _error;
  bool _saving = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    final repo = ref.read(moneyRepositoryProvider);
    try {
      final people = <MoneyRow>[];
      String? cursor;
      do {
        final p = await repo.list('/v1/people', const ListQuery(sort: 'name', filters: {'active': 'true'}, limit: 100), cursor);
        people.addAll(p.items);
        cursor = p.nextCursor;
      } while (cursor != null && people.length < 1000);
      Map<String, String> marks = {};
      try {
        marks = await repo.attendanceOn(_ymd(_day));
      } catch (_) {} // offline with no cached copy: start empty
      if (!mounted) return;
      setState(() {
        _people = people;
        _marks
          ..clear()
          ..addAll(marks);
        _error = null;
      });
    } catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  Future<void> _save() async {
    final l = AppLocalizations.of(context);
    setState(() => _saving = true);
    try {
      final row = await ref.read(moneyRepositoryProvider).attendanceDay(_ymd(_day), [
        for (final e in _marks.entries) {'person_id': e.key, 'status': e.value},
      ]);
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(row == null ? l.savedOffline : l.attendanceSaved)));
      }
    } catch (e) {
      if (mounted) showMoneyError(context, e);
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final people = _people;
    if (_error != null && people == null) {
      return EmptyState(icon: Icons.cloud_off, title: l.offlineData, action: TextButton(onPressed: _load, child: Text(l.retry)));
    }
    if (people == null) return const Center(child: CircularProgressIndicator());
    if (people.isEmpty) return EmptyState(icon: Icons.groups_outlined, title: l.noWorkers);
    return ContentWidth(
      child: Column(
        children: [
          ListTile(
            leading: const Icon(Icons.event),
            title: Text(_ymd(_day)),
            trailing: TextButton(
              onPressed: () async {
                final d = await showDatePicker(
                  context: context,
                  initialDate: _day,
                  firstDate: DateTime.now().subtract(const Duration(days: 365)),
                  lastDate: DateTime.now(),
                );
                if (d == null) return;
                setState(() => _day = d);
                await _load();
              },
              child: Text(l.date),
            ),
          ),
          Expanded(
            child: ListView.builder(
              itemCount: people.length,
              padding: const EdgeInsets.only(bottom: 96),
              itemBuilder: (c, i) {
                final p = people[i];
                return Card(
                  child: Padding(
                    padding: const EdgeInsets.all(Tokens.sm),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(p.name, style: Theme.of(c).textTheme.titleMedium),
                        Wrap(
                          spacing: Tokens.xs,
                          children: [
                            for (final s in const ['present', 'half', 'absent', 'leave', 'off'])
                              ChoiceChip(
                                key: Key('att-${p.name}-$s'),
                                label: Text(attLabel(l, s)),
                                selected: _marks[p.id] == s,
                                onSelected: (_) => setState(() => _marks[p.id] = s),
                              ),
                          ],
                        ),
                      ],
                    ),
                  ),
                );
              },
            ),
          ),
          SafeArea(
            top: false,
            child: Padding(
              padding: const EdgeInsets.all(Tokens.sm),
              child: SizedBox(
                width: double.infinity,
                child: FilledButton.icon(
                  key: const Key('att-save'),
                  onPressed: _saving || _marks.isEmpty ? null : _save,
                  icon: const Icon(Icons.check),
                  label: Text(l.saveAttendance),
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }
}

class _ExpensesList extends ConsumerWidget {
  const _ExpensesList();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final state = ref.watch(moneyListProvider(_expenses));
    final ctrl = ref.read(moneyListProvider(_expenses).notifier);
    final lang = Localizations.localeOf(context).languageCode;
    final cats = {for (final c in ref.watch(_expenseCategoriesProvider(lang)).value ?? const <MoneyLookup>[]) c.id: c.label};
    return ContentWidth(
      child: PagedListView<MoneyRow>(
        state: state,
        onRefresh: ctrl.refresh,
        onLoadMore: ctrl.loadMore,
        empty: EmptyState(icon: Icons.payments_outlined, title: l.noExpenses),
        itemBuilder: (c, r) => Card(
          child: ListTile(
            leading: const Icon(Icons.payments_outlined),
            title: Text(r.amount == null ? (cats[r.json['category']] ?? l.expenses) : moneyText(ref, c, r.amount!)),
            subtitle: Text(
              [
                if (r.amount != null) cats[r.json['category']] ?? l.expenses,
                r.json['date'] ?? '',
                if (r.status == 'pending') l.pendingApproval,
                if (r.status == 'rejected') l.rejected,
                if ((r.json['notes'] as String? ?? '').isNotEmpty) r.json['notes'],
              ].join(' · '),
            ),
          ),
        ),
      ),
    );
  }
}
