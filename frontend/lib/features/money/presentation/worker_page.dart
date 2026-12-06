import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../application/money_controllers.dart';
import '../data/money_repository.dart';
import 'money_widgets.dart';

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
    final canRecord = ref.watch(canProvider('worker_money.create')) && (ref.watch(orgAccessProvider).value?.seeMoney ?? true);
    final canUndo = ref.watch(canProvider('worker_money.edit'));
    final state = ref.watch(moneyListProvider(key));
    final ctrl = ref.read(moneyListProvider(key).notifier);

    Future<void> record(String kind, String title, {bool settle = false}) async {
      final body = await showAmountDialog(context, title: title, settleOption: settle);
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

    final title = person.value?.name ?? name ?? '';
    final balance = person.value?.balance;
    return Scaffold(
      appBar: AppBar(title: Text(title)),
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
                      onPressed: () => record('wage_paid', l.payWages, settle: true),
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
