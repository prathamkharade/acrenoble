import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../application/money_controllers.dart';
import '../data/money_repository.dart';
import 'money_widgets.dart';
import 'worker_form.dart';

/// One worker's money: balance, one-tap Give (advance) / Received (repayment) / Pay wages,
/// and the full ledger. Nothing is ever deleted: "Undo entry" appends a correction, and
/// settled or reversed entries stay visible with a label.
class WorkerPage extends ConsumerWidget {
  const WorkerPage({super.key, required this.personId, this.name});
  final String personId;
  final String? name;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final key = (path: '/v1/worker-ledger', person: personId);
    final person = ref.watch(personProvider(personId));
    final canMoney = ref.watch(canProvider('worker_money.view'));
    final canRecord = ref.watch(canProvider('worker_money.create')) && ref.watch(seeMoneyProvider);
    final canEdit = ref.watch(canProvider('people.edit'));
    final canUndo = ref.watch(canProvider('worker_money.edit'));
    final state = ref.watch(moneyListProvider(key));
    final ctrl = ref.read(moneyListProvider(key).notifier);

    Future<void> record(String kind, String title, {bool settle = false, num? initial}) async {
      final body = await showAmountDialog(context, title: title, settleOption: settle, initialAmount: initial);
      if (body == null || !context.mounted) return;
      try {
        final row = await ref.read(moneyRepositoryProvider).ledgerEntry({'person_id': personId, 'kind': kind, ...body});
        if (!context.mounted) return;
        if (row == null) {
          ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.savedOffline)));
        } else if (row.status == 'pending') {
          ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.pendingApproval)));
        }
      } catch (e) {
        if (context.mounted) showMoneyError(context, e);
      }
      ref.invalidate(personProvider(personId));
      await ctrl.refresh();
    }

    Future<void> undo(MoneyRow r) async {
      final ok = await showDialog<bool>(
        context: context,
        builder: (dc) => AlertDialog(
          content: Text(l.reverseConfirm),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
            FilledButton(onPressed: () => Navigator.of(dc).pop(true), child: Text(l.reverse)),
          ],
        ),
      );
      if (ok != true || !context.mounted) return;
      try {
        await ref.read(moneyRepositoryProvider).reverse(r.id);
      } catch (e) {
        if (context.mounted) showMoneyError(context, e);
      }
      ref.invalidate(personProvider(personId));
      await ctrl.refresh();
    }

    /// Pay wages: for a daily-wage worker first add wages from attendance for the unpaid days
    /// (from the day after the last calculated period), then pay what the farm owes.
    Future<void> payWages() async {
      final p = person.value;
      var owed = p?.balance == null ? null : -p!.balance!;
      if (p != null && p.json['wage_type'] == 'daily') {
        final range = await _wageRange(context, state.items, p.json['joined_on'] as String?);
        if (range == null || !context.mounted) return; // cancelled
        if (range.$1.isNotEmpty) {
          try {
            final e = await ref.read(moneyRepositoryProvider).computeWages(personId, range.$1, range.$2);
            if (context.mounted && e.amount != null) {
              ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.wagesAdded(moneyText(ref, context, e.amount!)))));
            }
          } catch (e) {
            // no_attendance / wages_overlap: say why and carry on to the payment
            if (context.mounted) showMoneyError(context, e);
          }
          ref.invalidate(personProvider(personId));
          await ctrl.refresh();
          try {
            final fresh = await ref.read(personProvider(personId).future);
            owed = fresh.balance == null ? null : -fresh.balance!;
          } catch (_) {}
          if (!context.mounted) return;
        }
      }
      await record('wage_paid', l.payWages, settle: true, initial: owed);
    }

    final title = person.value?.name ?? name ?? '';
    final balance = person.value?.balance;
    return Scaffold(
      appBar: AppBar(
        title: Text(title),
        actions: [
          if (canEdit && person.value != null)
            IconButton(
              key: const Key('worker-edit'),
              tooltip: l.editWorker,
              icon: const Icon(Icons.edit_outlined),
              onPressed: () async {
                final row = await showWorkerForm(context, ref, person: person.value);
                if (row == null) return;
                ref.invalidate(personProvider(personId));
                ref.invalidate(moneyListProvider((path: '/v1/people', person: null)));
              },
            ),
        ],
      ),
      body: ContentWidth(
        child: Column(
          children: [
            if (canMoney && balance != null)
              Padding(
                padding: const EdgeInsets.all(Tokens.sm),
                child: Align(alignment: Alignment.centerLeft, child: BalanceChip(key: const Key('worker-balance'), balance: balance)),
              ),
            if (canRecord)
              Padding(
                padding: const EdgeInsets.symmetric(horizontal: Tokens.sm),
                child: Wrap(
                  spacing: Tokens.sm,
                  runSpacing: Tokens.xs,
                  children: [
                    FilledButton.icon(
                      key: const Key('ledger-give'),
                      onPressed: () => record('advance', l.give),
                      icon: const Icon(Icons.call_made),
                      label: Text(l.give),
                    ),
                    FilledButton.tonalIcon(
                      key: const Key('ledger-received'),
                      onPressed: () => record('repayment', l.received, settle: true),
                      icon: const Icon(Icons.call_received),
                      label: Text(l.received),
                    ),
                    OutlinedButton.icon(
                      key: const Key('ledger-pay-wages'),
                      onPressed: payWages,
                      icon: const Icon(Icons.payments_outlined),
                      label: Text(l.payWages),
                    ),
                  ],
                ),
              ),
            Expanded(
              child: PagedListView<MoneyRow>(
                state: state,
                onRefresh: () async {
                  ref.invalidate(personProvider(personId));
                  await ctrl.refresh();
                },
                onLoadMore: ctrl.loadMore,
                empty: EmptyState(icon: Icons.receipt_long_outlined, title: l.noLedger),
                itemBuilder: (c, r) {
                  final reversed = r.json['reversed_by'] != null;
                  final isReversal = r.json['reverses'] != null;
                  final settled = r.json['settled_by'] != null;
                  final tags = [
                    if (r.status == 'pending') l.pendingApproval,
                    if (r.status == 'rejected') l.rejected,
                    if (reversed) l.reversed,
                    if (settled) l.settled,
                  ];
                  final effect = r.json['effect'] as num?;
                  return Card(
                    child: ListTile(
                      leading: Icon(
                        (effect ?? 0) >= 0 ? Icons.call_made : Icons.call_received,
                        semanticLabel: ledgerKindLabel(l, r.kind),
                      ),
                      title: Text.rich(
                        TextSpan(
                          text: ledgerKindLabel(l, r.kind),
                          children: [
                            if (r.amount != null) ...[
                              const TextSpan(text: ' · '),
                              TextSpan(
                                text: moneyText(ref, c, r.amount!.abs()),
                                style: reversed || r.status == 'rejected'
                                    ? const TextStyle(decoration: TextDecoration.lineThrough)
                                    : null,
                              ),
                            ],
                          ],
                        ),
                      ),
                      subtitle: Text([r.json['date'] ?? '', ...tags].join(' · ')),
                      trailing: canUndo && r.status == 'posted' && !reversed && !isReversal
                          ? IconButton(
                              key: Key('undo-${r.id}'),
                              tooltip: l.reverse,
                              icon: const Icon(Icons.undo),
                              onPressed: () => undo(r),
                            )
                          : null,
                    ),
                  );
                },
              ),
            ),
          ],
        ),
      ),
    );
  }
}

String _ymd(DateTime d) =>
    '${d.year.toString().padLeft(4, '0')}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';

/// Period for wages from attendance: from the day after the newest calculated period (else the
/// joining day within the last 31 days, else the 1st of the month) to today.
/// null = cancelled; ('', '') = pay without calculating.
Future<(String, String)?> _wageRange(BuildContext context, List<MoneyRow> ledger, String? joined) async {
  final l = AppLocalizations.of(context);
  final today = DateTime.now();
  DateTime from = DateTime(today.year, today.month);
  final last = ledger
      .where((e) => e.kind == 'wage_earned' && e.status == 'posted' && e.json['reversed_by'] == null)
      .map((e) => DateTime.tryParse(e.json['period_to'] as String? ?? ''))
      .whereType<DateTime>()
      .fold<DateTime?>(null, (a, b) => a == null || b.isAfter(a) ? b : a);
  final j = DateTime.tryParse(joined ?? '');
  if (last != null) {
    from = last.add(const Duration(days: 1));
  } else if (j != null && today.difference(j).inDays <= 31) {
    from = j;
  }
  if (from.isAfter(today)) from = DateTime(today.year, today.month, today.day);
  var to = DateTime(today.year, today.month, today.day);
  var calc = true;
  return showDialog<(String, String)?>(
    context: context,
    builder: (dc) => StatefulBuilder(
      builder: (dc, set) {
        Widget day(String label, DateTime v, Key key, void Function(DateTime) onPick) => ListTile(
          key: key,
          contentPadding: EdgeInsets.zero,
          enabled: calc,
          title: Text(label),
          subtitle: Text(_ymd(v)),
          trailing: const Icon(Icons.event),
          onTap: () async {
            final d = await showDatePicker(context: dc, initialDate: v, firstDate: DateTime(2000), lastDate: today);
            if (d != null) set(() => onPick(d));
          },
        );
        return AlertDialog(
          title: Text(l.payWages),
          scrollable: true,
          content: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              CheckboxListTile(
                key: const Key('wages-calc'),
                contentPadding: EdgeInsets.zero,
                value: calc,
                title: Text(l.calcWagesFirst),
                onChanged: (v) => set(() => calc = v ?? true),
              ),
              day(l.wagesFrom, from, const Key('wages-from'), (d) => from = d.isAfter(to) ? to : d),
              day(l.wagesTo, to, const Key('wages-to'), (d) => to = d.isBefore(from) ? from : d),
            ],
          ),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(), child: Text(l.cancel)),
            FilledButton(
              key: const Key('wages-next'),
              onPressed: () => Navigator.of(dc).pop(calc ? (_ymd(from), _ymd(to)) : ('', '')),
              child: Text(l.next),
            ),
          ],
        );
      },
    ),
  );
}
