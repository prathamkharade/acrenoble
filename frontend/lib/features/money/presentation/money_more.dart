import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';
import 'package:uuid/uuid.dart';

import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../application/money_controllers.dart';
import '../data/money_repository.dart';
import 'payment_form_page.dart' show payMethodLabel;

const paymentsKey = (path: '/v1/payments', person: null);
const budgetsKey = (path: '/v1/budgets', person: null);

String _amt(num? n) => n == null ? '—' : n.toStringAsFixed(2);

String paymentStatusLabel(AppLocalizations l, String s) => switch (s) {
  'pending' => l.pendingApproval,
  'rejected' => l.rejected,
  _ => '',
};

/// Money → Payments: paid out / received, newest first; tap → edit.
class PaymentsList extends ConsumerWidget {
  const PaymentsList({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final state = ref.watch(moneyListProvider(paymentsKey));
    final ctrl = ref.read(moneyListProvider(paymentsKey).notifier);
    final canEdit = ref.watch(canProvider('payments.edit'));
    return ContentWidth(
      child: PagedListView<MoneyRow>(
        state: state,
        onRefresh: ctrl.refresh,
        onLoadMore: ctrl.loadMore,
        empty: EmptyState(icon: Icons.payments_outlined, title: l.noPayments),
        itemBuilder: (c, r) {
          final out = r.json['direction'] == 'out';
          final allocs = (r.json['allocations'] as List?)?.length ?? 0;
          // M13-B2: a loan's money is managed on the loan page (its schedule is rebuilt from the payments)
          final loanId = ((r.json['allocations'] as List?) ?? const [])
              .map((a) => (a as Map)['loan_id'])
              .whereType<String>()
              .firstOrNull;
          return Card(
            child: ListTile(
              key: Key('payment-${r.id}'),
              leading: Icon(out ? Icons.call_made : Icons.call_received),
              title: Text('${r.json['party_name'] ?? ''}', overflow: TextOverflow.ellipsis),
              subtitle: Text(
                [
                  _amt(r.amount),
                  r.json['date'] ?? '',
                  out ? l.direction_out : l.direction_in,
                  if (r.json['method'] != null) payMethodLabel(l, r.json['method'] as String),
                  if (loanId != null) l.ln_loan else if (allocs > 0) l.billsSettled(allocs),
                  paymentStatusLabel(l, r.status),
                ].where((x) => '$x'.isNotEmpty).join(' · '),
              ),
              onTap: loanId != null
                  ? (ref.watch(canProvider('loans.view')) ? () => context.push('/money/loans/$loanId') : null)
                  : canEdit
                  ? () async {
                      final saved = await context.push<bool>('/money/payment?id=${r.id}');
                      if (saved == true) await ctrl.refresh();
                    }
                  : null,
            ),
          );
        },
      ),
    );
  }
}

/// Money → Budgets: amount vs actual for each period (tap → edit).
class BudgetsList extends ConsumerWidget {
  const BudgetsList({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final state = ref.watch(moneyListProvider(budgetsKey));
    final ctrl = ref.read(moneyListProvider(budgetsKey).notifier);
    final canEdit = ref.watch(canProvider('budgets.edit'));
    return ContentWidth(
      child: PagedListView<MoneyRow>(
        state: state,
        onRefresh: ctrl.refresh,
        onLoadMore: ctrl.loadMore,
        empty: EmptyState(icon: Icons.account_balance_wallet_outlined, title: l.noBudgets),
        itemBuilder: (c, r) {
          final actual = r.json['actual'] as num?;
          final over = actual != null && r.amount != null && actual > r.amount!;
          return Card(
            child: ListTile(
              key: Key('budget-${r.id}'),
              leading: Icon(over ? Icons.warning_amber_rounded : Icons.account_balance_wallet_outlined),
              title: Text(r.name.isEmpty ? '${r.json['period_from']} – ${r.json['period_to']}' : r.name),
              subtitle: Text(
                [
                  '${r.json['period_from'] ?? ''} – ${r.json['period_to'] ?? ''}',
                  l.budgetActual(_amt(actual), _amt(r.amount)),
                  if (over) l.overBudget,
                ].join(' · '),
              ),
              onTap: canEdit
                  ? () async {
                      if (await showBudgetDialog(context, ref, r)) await ctrl.refresh();
                    }
                  : null,
            ),
          );
        },
      ),
    );
  }
}

String _ymd(DateTime d) =>
    '${d.year.toString().padLeft(4, '0')}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';

/// Add or edit a budget: name, period, amount, optional expense category. Online.
Future<bool> showBudgetDialog(BuildContext context, WidgetRef ref, MoneyRow? budget) async {
  final l = AppLocalizations.of(context);
  final lang = Localizations.localeOf(context).languageCode;
  final repo = ref.read(moneyRepositoryProvider);
  List<MoneyLookup> cats = const [];
  try {
    cats = await repo.lookups('expense_category', lang);
  } catch (_) {}
  if (!context.mounted) return false;
  final j = budget?.json ?? const <String, dynamic>{};
  final now = DateTime.now();
  final name = TextEditingController(text: j['name'] as String? ?? '');
  final amount = TextEditingController(text: j['amount'] == null ? '' : '${j['amount']}');
  var from = j['period_from'] as String? ?? _ymd(DateTime(now.year, now.month));
  var to = j['period_to'] as String? ?? _ymd(DateTime(now.year, now.month + 1, 0));
  String? cat = j['category'] as String?;
  if (!cats.any((c) => c.id == cat)) cat = null;
  String? err;
  Future<String?> pick(BuildContext dc, String v) async {
    final d = await showDatePicker(
      context: dc,
      initialDate: DateTime.tryParse(v) ?? now,
      firstDate: DateTime(2000),
      lastDate: DateTime(now.year + 5),
    );
    return d == null ? null : _ymd(d);
  }

  final ok = await showDialog<bool>(
    context: context,
    builder: (dc) => StatefulBuilder(
      builder: (dc, set) => AlertDialog(
        title: Text(budget == null ? l.addBudget : l.editBudget),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            TextField(
              key: const Key('budget-name'),
              controller: name,
              decoration: InputDecoration(labelText: l.name),
            ),
            ListTile(
              contentPadding: EdgeInsets.zero,
              title: Text(l.periodFrom),
              trailing: Text(from),
              onTap: () async {
                final v = await pick(dc, from);
                if (v != null) set(() => from = v);
              },
            ),
            ListTile(
              contentPadding: EdgeInsets.zero,
              title: Text(l.periodTo),
              trailing: Text(to),
              onTap: () async {
                final v = await pick(dc, to);
                if (v != null) set(() => to = v);
              },
            ),
            TextField(
              key: const Key('budget-amount'),
              controller: amount,
              keyboardType: const TextInputType.numberWithOptions(decimal: true),
              decoration: InputDecoration(labelText: l.amount, errorText: err),
            ),
            if (cats.isNotEmpty)
              DropdownButtonFormField<String?>(
                initialValue: cat,
                isExpanded: true,
                decoration: InputDecoration(labelText: l.category),
                items: [
                  DropdownMenuItem(value: null, child: Text(l.allCategories)),
                  for (final c in cats)
                    DropdownMenuItem(
                      value: c.id,
                      child: Text(c.label, overflow: TextOverflow.ellipsis),
                    ),
                ],
                onChanged: (v) => set(() => cat = v),
              ),
          ],
        ),
        actions: [
          if (budget != null && ref.read(canProvider('budgets.delete')))
            TextButton(
              onPressed: () async {
                try {
                  await repo.sendJson('DELETE', '/v1/budgets/${budget.id}');
                  if (dc.mounted) Navigator.of(dc).pop(true);
                } catch (e) {
                  set(() => err = ApiException.from(e).message);
                }
              },
              child: Text(l.delete),
            ),
          TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
          FilledButton(
            key: const Key('budget-save'),
            onPressed: () async {
              final a = num.tryParse(amount.text.trim().replaceAll(',', '.'));
              if (a == null || a <= 0 || to.compareTo(from) < 0) {
                set(() => err = l.enterAmount);
                return;
              }
              final body = {
                'name': name.text.trim(),
                'period_from': from,
                'period_to': to,
                'amount': a,
                'category': cat,
              };
              try {
                if (budget == null) {
                  await repo.sendJson('POST', '/v1/budgets', {'id': const Uuid().v7(), ...body});
                } else {
                  await repo.sendJson('PATCH', '/v1/budgets/${budget.id}', {...body, 'version': budget.version});
                }
                if (dc.mounted) Navigator.of(dc).pop(true);
              } catch (e) {
                set(() => err = ApiException.from(e).message);
              }
            },
            child: Text(l.save),
          ),
        ],
      ),
    ),
  );
  return ok == true;
}

final _duesProvider = FutureProvider.autoDispose<(List<Map<String, dynamic>>, List<Map<String, dynamic>>)>((ref) async {
  final repo = ref.read(moneyRepositoryProvider);
  final canPay = ref.read(canProvider('payments.view'));
  final canSales = ref.read(canProvider('sales.view'));
  List<Map<String, dynamic>> items(Map<String, dynamic> j) =>
      ((j['items'] as List?) ?? const []).cast<Map<String, dynamic>>();
  final pay = canPay ? items(await repo.getJson('/v1/payables')) : <Map<String, dynamic>>[];
  final rec = canSales ? items(await repo.getJson('/v1/receivables')) : <Map<String, dynamic>>[];
  return (pay, rec);
});

/// Money → Dues: what the farm owes each supplier and what each buyer owes the farm.
class DuesView extends ConsumerWidget {
  const DuesView({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final d = ref.watch(_duesProvider);
    Widget head(String s, num total) => ListTile(
      title: Text(s, style: Theme.of(context).textTheme.titleMedium),
      trailing: Text(_amt(total), style: Theme.of(context).textTheme.titleMedium),
    );
    Widget row(Map<String, dynamic> x, int count) => ListTile(
      leading: const Icon(Icons.storefront_outlined),
      title: Text((x['party_name'] as String?)?.isNotEmpty == true ? x['party_name'] as String : l.walkIn),
      subtitle: Text(l.duesSince(count, '${x['oldest_date'] ?? ''}')),
      trailing: Text(_amt(x['owed'] as num?)),
    );
    return ContentWidth(
      child: d.when(
        loading: () => const Center(child: CircularProgressIndicator()),
        error: (e, _) => Center(child: Text(ApiException.from(e).message)),
        data: (v) {
          final (pay, rec) = v;
          num sum(List<Map<String, dynamic>> xs) => xs.fold<num>(0, (s, x) => s + ((x['owed'] as num?) ?? 0));
          if (pay.isEmpty && rec.isEmpty) return EmptyState(icon: Icons.handshake_outlined, title: l.noDues);
          return RefreshIndicator(
            onRefresh: () async => ref.invalidate(_duesProvider),
            child: ListView(
              key: const Key('dues-list'),
              padding: const EdgeInsets.only(bottom: 96),
              children: [
                if (pay.isNotEmpty) ...[
                  head(l.payables, sum(pay)),
                  for (final x in pay) row(x, (x['purchases'] as num?)?.toInt() ?? 0),
                ],
                if (rec.isNotEmpty) ...[
                  head(l.receivables, sum(rec)),
                  for (final x in rec) row(x, (x['sales'] as num?)?.toInt() ?? 0),
                ],
              ],
            ),
          );
        },
      ),
    );
  }
}

/// Shown where the FAB of Payments opens the form.
Future<void> addPayment(BuildContext context, WidgetRef ref) async {
  final saved = await context.push<bool>('/money/payment');
  if (saved == true) await ref.read(moneyListProvider(paymentsKey).notifier).refresh();
}

/// Used by the Budgets FAB.
Future<void> addBudget(BuildContext context, WidgetRef ref) async {
  if (await showBudgetDialog(context, ref, null)) await ref.read(moneyListProvider(budgetsKey).notifier).refresh();
}
