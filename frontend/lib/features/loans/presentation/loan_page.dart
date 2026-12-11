import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../ledger/presentation/books_widgets.dart';
import '../data/loans_repository.dart';
import 'loan_forms.dart';

/// One loan: terms, what is received / outstanding / overdue, the schedule (derived on the server from the
/// terms and every repayment), and Receive / Repay (payments allocated to the loan).
class LoanPage extends ConsumerWidget {
  const LoanPage({super.key, required this.loanId});
  final String loanId;

  Future<void> _reload(WidgetRef ref) async {
    ref.invalidate(loanProvider(loanId));
    ref.invalidate(loanListProvider);
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final data = ref.watch(loanProvider(loanId));
    final canEdit = ref.watch(canProvider('loans.edit'));
    final canPay = ref.watch(canProvider('payments.create'));
    final loan = data.value;
    return Scaffold(
      appBar: AppBar(
        title: Text(loan == null ? l.ln_loan : '${loan['lender_name']}'),
        actions: [
          if (loan != null && canEdit)
            IconButton(
              key: const Key('loan-edit'),
              tooltip: l.ln_editLoan,
              icon: const Icon(Icons.edit_outlined),
              onPressed: () async {
                if (await showLoanForm(context, ref, loan) != null) await _reload(ref);
              },
            ),
          if (loan != null && ref.watch(canProvider('loans.delete')) && (loan['payments'] as num? ?? 0) == 0)
            IconButton(
              key: const Key('loan-delete'),
              tooltip: l.delete,
              icon: const Icon(Icons.delete_outline),
              onPressed: () async {
                final ok = await showDialog<bool>(
                  context: context,
                  builder: (c) => AlertDialog(
                    content: Text(l.ln_deleteQ),
                    actions: [
                      TextButton(onPressed: () => Navigator.pop(c, false), child: Text(l.cancel)),
                      FilledButton(onPressed: () => Navigator.pop(c, true), child: Text(l.delete)),
                    ],
                  ),
                );
                if (ok != true) return;
                try {
                  await ref.read(loansRepositoryProvider).deleteLoan(loanId);
                  ref.invalidate(loanListProvider);
                  if (context.mounted) context.pop();
                } catch (e) {
                  if (context.mounted) showBookError(context, e);
                }
              },
            ),
        ],
      ),
      body: data.when(
        loading: () => const Center(child: CircularProgressIndicator()),
        error: (e, _) => EmptyState(icon: Icons.cloud_off, title: loanError(l, e)),
        data: (j) {
          final insts = rowsOf(j['installments']);
          final active = j['status'] == 'active';
          final toReceive = (j['principal'] as num? ?? 0) - (j['disbursed'] as num? ?? 0);
          return ContentWidth(
            child: RefreshIndicator(
              onRefresh: () => _reload(ref),
              child: ListView(
                padding: const EdgeInsets.only(bottom: 96),
                children: [
                  if (j['_offline'] == true) ListTile(leading: const Icon(Icons.cloud_off), title: Text(l.ln_offline)),
                  ListTile(
                    title: Text('${loanKindLabel(l, '${j['kind']}')} · ${loanMethodLabel(l, '${j['method']}')}'),
                    subtitle: Text(
                      [
                        l.ln_termsLine('${j['rate_pct']}', '${j['tenure_months']}', '${j['start_on']}'),
                        if ((j['moratorium_months'] as num? ?? 0) > 0) l.ln_moratoriumLine('${j['moratorium_months']}'),
                        loanStatusLabel(l, '${j['status']}'),
                        if ('${j['purpose'] ?? ''}'.isNotEmpty) j['purpose'],
                      ].join(' · '),
                    ),
                  ),
                  AmountRow(label: l.ln_principal, amount: j['principal'] as num? ?? 0),
                  AmountRow(label: l.ln_received, amount: j['disbursed'] as num? ?? 0),
                  AmountRow(
                    key: const Key('loan-outstanding'),
                    label: l.ln_outstanding,
                    amount: j['outstanding'] as num? ?? 0,
                    strong: true,
                  ),
                  if ((j['overdue_amount'] as num? ?? 0) > 0)
                    AmountRow(key: const Key('loan-overdue'), label: l.ln_overdue, amount: j['overdue_amount'] as num),
                  if (canPay && active)
                    Padding(
                      padding: const EdgeInsets.all(Tokens.md),
                      child: Wrap(
                        spacing: Tokens.sm,
                        runSpacing: Tokens.sm,
                        children: [
                          if (toReceive > 0.005)
                            OutlinedButton.icon(
                              key: const Key('loan-receive'),
                              style: OutlinedButton.styleFrom(minimumSize: const Size(0, Tokens.touch)),
                              icon: const Icon(Icons.call_received),
                              label: Text(l.ln_receive),
                              onPressed: () async {
                                if (await showLoanPaymentForm(context, ref, j, 'in')) await _reload(ref);
                              },
                            ),
                          FilledButton.icon(
                            key: const Key('loan-repay'),
                            style: FilledButton.styleFrom(minimumSize: const Size(0, Tokens.touch)),
                            icon: const Icon(Icons.call_made),
                            label: Text(l.ln_repay),
                            onPressed: () async {
                              if (await showLoanPaymentForm(context, ref, j, 'out')) await _reload(ref);
                            },
                          ),
                        ],
                      ),
                    ),
                  if ((j['payments'] as num? ?? 0) > 0) _LoanPayments(loan: j, onChanged: () => _reload(ref)),
                  ReportHeading(l.ln_schedule),
                  for (final i in insts) _InstallmentRow(i: i),
                ],
              ),
            ),
          );
        },
      ),
    );
  }
}

class _InstallmentRow extends ConsumerWidget {
  const _InstallmentRow({required this.i});
  final Json i;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final p = i['principal'] as num;
    final it = i['interest'] as num;
    final paid = (i['paid_principal'] as num) + (i['paid_interest'] as num);
    final status = '${i['status']}';
    final pre = i['prepayment'] == true;
    return AmountRow(
      key: Key('inst-${i['no']}'),
      label: pre ? '${i['due_on']} · ${l.ln_prepayment}' : '${i['no']}. ${i['due_on']}',
      sub: [
        if (!pre) l.ln_split(bookMoney(ref, context, p), bookMoney(ref, context, it)),
        if (!pre) installmentStatusLabel(l, status),
        if (status == 'part' || (status == 'overdue' && paid > 0)) l.ln_paidSoFar(bookMoney(ref, context, paid)),
      ].join(' · '),
      amount: p + it,
    );
  }
}

/// The loan's payments (received and repaid); a wrong one is deleted here and the schedule re-built.
class _LoanPayments extends ConsumerStatefulWidget {
  const _LoanPayments({required this.loan, required this.onChanged});
  final Json loan;
  final Future<void> Function() onChanged;

  @override
  ConsumerState<_LoanPayments> createState() => _LoanPaymentsState();
}

class _LoanPaymentsState extends ConsumerState<_LoanPayments> {
  late Future<List<Json>> _f = _load();

  Future<List<Json>> _load() =>
      ref.read(loansRepositoryProvider).payments(widget.loan['lender_id'] as String, widget.loan['id'] as String);

  @override
  void didUpdateWidget(_LoanPayments old) {
    super.didUpdateWidget(old);
    if (old.loan['version'] != widget.loan['version'] || old.loan['outstanding'] != widget.loan['outstanding']) {
      _f = _load();
    }
  }

  Future<void> _delete(Json p) async {
    final l = AppLocalizations.of(context);
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        content: Text(l.ln_deletePaymentQ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(c, false), child: Text(l.cancel)),
          FilledButton(
            key: const Key('loanpay-delete-confirm'),
            onPressed: () => Navigator.pop(c, true),
            child: Text(l.delete),
          ),
        ],
      ),
    );
    if (ok != true) return;
    try {
      await ref.read(loansRepositoryProvider).deletePayment(p['id'] as String);
      setState(() => _f = _load());
      await widget.onChanged();
    } catch (e) {
      if (mounted) showBookError(context, e);
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final canDelete = ref.watch(canProvider('payments.delete'));
    return FutureBuilder<List<Json>>(
      future: _f,
      builder: (c, s) {
        final rows = s.data ?? const <Json>[];
        return Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            ReportHeading(l.ln_payments),
            for (final p in rows)
              Builder(
                builder: (c) {
                  final a = ((p['allocations'] as List?) ?? const []).cast<Map<String, dynamic>>().firstWhere(
                    (x) => x['loan_id'] == widget.loan['id'],
                    orElse: () => const {},
                  );
                  final out = p['direction'] == 'out';
                  return Row(
                    children: [
                      Expanded(
                        child: AmountRow(
                          key: Key('loanpay-${p['id']}'),
                          label: '${p['date']} · ${out ? l.ln_repay : l.ln_receive}',
                          sub: [
                            if (out && a['principal'] != null)
                              l.ln_split(
                                bookMoney(ref, c, a['principal'] as num),
                                bookMoney(ref, c, a['interest'] as num? ?? 0),
                              ),
                            if (a['prepay'] == true) l.ln_prepayment,
                            if (p['status'] == 'pending') l.bk_pending,
                          ].join(' · '),
                          amount: (a['amount'] as num?) ?? (p['amount'] as num? ?? 0),
                        ),
                      ),
                      if (canDelete && p['sale_return_id'] == null)
                        IconButton(
                          tooltip: l.delete,
                          icon: const Icon(Icons.delete_outline),
                          onPressed: () => _delete(p),
                        ),
                    ],
                  );
                },
              ),
          ],
        );
      },
    );
  }
}
