import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../ledger/presentation/books_widgets.dart';
import '../data/loans_repository.dart';

const loanKinds = ['term', 'crop', 'kcc', 'gold', 'equipment', 'informal'];
const loanMethods = ['emi', 'reducing', 'flat', 'bullet'];
const financeKinds = ['insurance', 'subsidy', 'scheme', 'tax', 'other'];
const financeStatuses = ['applied', 'active', 'claimed', 'received', 'rejected', 'expired', 'closed'];

String loanKindLabel(AppLocalizations l, String k) => switch (k) {
  'term' => l.ln_kind_term,
  'crop' => l.ln_kind_crop,
  'kcc' => l.ln_kind_kcc,
  'gold' => l.ln_kind_gold,
  'equipment' => l.ln_kind_equipment,
  'informal' => l.ln_kind_informal,
  _ => k,
};

String loanMethodLabel(AppLocalizations l, String m) => switch (m) {
  'emi' => l.ln_method_emi,
  'reducing' => l.ln_method_reducing,
  'flat' => l.ln_method_flat,
  'bullet' => l.ln_method_bullet,
  _ => m,
};

String loanStatusLabel(AppLocalizations l, String s) => switch (s) {
  'active' => l.ln_status_active,
  'closed' => l.ln_status_closed,
  'written_off' => l.ln_status_written_off,
  _ => s,
};

String installmentStatusLabel(AppLocalizations l, String s) => switch (s) {
  'due' => l.ln_inst_due,
  'part' => l.ln_inst_part,
  'paid' => l.ln_inst_paid,
  'overdue' => l.ln_inst_overdue,
  _ => s,
};

String financeKindLabel(AppLocalizations l, String k) => switch (k) {
  'insurance' => l.ln_fk_insurance,
  'subsidy' => l.ln_fk_subsidy,
  'scheme' => l.ln_fk_scheme,
  'tax' => l.ln_fk_tax,
  'other' => l.ln_fk_other,
  _ => k,
};

String financeStatusLabel(AppLocalizations l, String s) => switch (s) {
  'applied' => l.ln_fs_applied,
  'active' => l.ln_fs_active,
  'claimed' => l.ln_fs_claimed,
  'received' => l.ln_fs_received,
  'rejected' => l.ln_fs_rejected,
  'expired' => l.ln_fs_expired,
  'closed' => l.ln_fs_closed,
  _ => s,
};

/// The server's field errors in the user's words where we know them, else its message.
String loanError(AppLocalizations l, Object e) {
  final x = ApiException.from(e);
  final f = x.fields;
  if (f.values.contains('over_open_amount')) return l.ln_errTooMuch;
  if (f.values.contains('not_below_tenure')) return l.ln_errMoratorium;
  if (f.values.contains('before_start')) return l.ln_errDates;
  if (x.code == 'loan_has_payments') return l.ln_errHasPayments;
  return bookError(l, e);
}

final _num = FilteringTextInputFormatter.allow(RegExp(r'[0-9.]'));

double? _parse(TextEditingController c) => double.tryParse(c.text.trim());

/// A party picker for [kinds] with "New…" (creates a party of the first kind).
class PartyField extends ConsumerStatefulWidget {
  const PartyField({
    super.key,
    required this.kinds,
    required this.label,
    required this.value,
    required this.onChanged,
    this.enabled = true,
  });
  final List<String> kinds;
  final String label;
  final String? value;
  final ValueChanged<String?> onChanged;
  final bool enabled;

  @override
  ConsumerState<PartyField> createState() => _PartyFieldState();
}

class _PartyFieldState extends ConsumerState<PartyField> {
  List<Json>? _parties;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final p = await ref.read(loansRepositoryProvider).parties(widget.kinds);
      if (mounted) setState(() => _parties = p);
    } catch (_) {
      if (mounted) setState(() => _parties = const []);
    }
  }

  Future<void> _new() async {
    final l = AppLocalizations.of(context);
    final name = TextEditingController();
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: Text(widget.label),
        content: TextField(
          key: const Key('party-new-name'),
          controller: name,
          autofocus: true,
          decoration: InputDecoration(labelText: l.ln_partyName),
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(c, false), child: Text(l.cancel)),
          FilledButton(key: const Key('party-new-save'), onPressed: () => Navigator.pop(c, true), child: Text(l.save)),
        ],
      ),
    );
    if (ok != true || name.text.trim().isEmpty) return;
    try {
      final p = await ref.read(loansRepositoryProvider).createParty(widget.kinds.first, name.text.trim());
      if (!mounted) return;
      setState(() => _parties = [...?_parties, p]);
      widget.onChanged(p['id'] as String);
    } catch (e) {
      if (mounted) showBookError(context, e);
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final items = _parties;
    if (items == null) return const LinearProgressIndicator();
    final has = items.any((p) => p['id'] == widget.value);
    return Row(
      children: [
        Expanded(
          child: DropdownButtonFormField<String>(
            key: Key('${widget.key is ValueKey ? (widget.key! as ValueKey).value : 'party'}-dd'),
            isExpanded: true,
            initialValue: has ? widget.value : null,
            decoration: InputDecoration(labelText: widget.label),
            items: [
              for (final p in items)
                DropdownMenuItem(
                  value: p['id'] as String,
                  child: Text('${p['name']}', overflow: TextOverflow.ellipsis),
                ),
            ],
            onChanged: widget.enabled ? widget.onChanged : null,
          ),
        ),
        if (widget.enabled)
          IconButton(
            key: const Key('party-new'),
            tooltip: l.ln_newParty,
            icon: const Icon(Icons.person_add_alt),
            onPressed: _new,
          ),
      ],
    );
  }
}

/// Add or edit a loan; shows what the terms give (installment, total interest) before saving.
/// Returns the saved loan.
Future<Json?> showLoanForm(BuildContext context, WidgetRef ref, Json? loan) async {
  final l = AppLocalizations.of(context);
  String? lender = loan?['lender_id'] as String?;
  var kind = loan?['kind'] as String? ?? 'term';
  var method = loan?['method'] as String? ?? 'emi';
  var start = loan?['start_on'] as String? ?? ymd(DateTime.now());
  final principal = TextEditingController(text: loan == null ? '' : '${loan['principal'] ?? ''}');
  final rate = TextEditingController(text: loan == null ? '' : '${loan['rate_pct']}');
  final tenure = TextEditingController(text: loan == null ? '12' : '${loan['tenure_months']}');
  final moratorium = TextEditingController(text: loan == null ? '0' : '${loan['moratorium_months']}');
  final purpose = TextEditingController(text: loan?['purpose'] as String? ?? '');
  Json? preview;
  String? err;
  Json terms() => {
    'principal': _parse(principal),
    'rate_pct': _parse(rate),
    'method': method,
    'tenure_months': int.tryParse(tenure.text.trim()),
    'moratorium_months': int.tryParse(moratorium.text.trim()) ?? 0,
    'start_on': start,
  };
  return showDialog<Json>(
    context: context,
    builder: (c) => StatefulBuilder(
      builder: (c, set) {
        Future<void> doPreview() async {
          try {
            final p = await ref.read(loansRepositoryProvider).preview(terms());
            set(() {
              preview = p;
              err = null;
            });
          } catch (e) {
            set(() {
              preview = null;
              err = loanError(l, e);
            });
          }
        }

        // the first repaying installment (after any interest-only months)
        final first = preview == null
            ? null
            : rowsOf(preview!['installments']).where((x) => (x['principal'] as num) > 0).firstOrNull;
        return AlertDialog(
          title: Text(loan == null ? l.ln_addLoan : l.ln_editLoan),
          scrollable: true,
          content: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              PartyField(
                key: const ValueKey('loan-lender'),
                kinds: const ['lender'],
                label: l.ln_lender,
                value: lender,
                enabled: loan == null || (loan['payments'] as num? ?? 0) == 0,
                onChanged: (v) => set(() => lender = v),
              ),
              DropdownButtonFormField<String>(
                key: const Key('loan-kind'),
                isExpanded: true,
                initialValue: kind,
                decoration: InputDecoration(labelText: l.ln_kind),
                items: [for (final k in loanKinds) DropdownMenuItem(value: k, child: Text(loanKindLabel(l, k)))],
                onChanged: (v) => set(() => kind = v ?? kind),
              ),
              TextField(
                key: const Key('loan-principal'),
                controller: principal,
                keyboardType: const TextInputType.numberWithOptions(decimal: true),
                inputFormatters: [_num],
                decoration: InputDecoration(labelText: l.ln_principal),
              ),
              TextField(
                key: const Key('loan-rate'),
                controller: rate,
                keyboardType: const TextInputType.numberWithOptions(decimal: true),
                inputFormatters: [_num],
                decoration: InputDecoration(labelText: l.ln_rate),
              ),
              DropdownButtonFormField<String>(
                key: const Key('loan-method'),
                isExpanded: true,
                initialValue: method,
                decoration: InputDecoration(labelText: l.ln_method),
                items: [
                  for (final m in loanMethods)
                    DropdownMenuItem(
                      value: m,
                      child: Text(loanMethodLabel(l, m), overflow: TextOverflow.ellipsis),
                    ),
                ],
                onChanged: (v) => set(() => method = v ?? method),
              ),
              TextField(
                key: const Key('loan-tenure'),
                controller: tenure,
                keyboardType: TextInputType.number,
                inputFormatters: [FilteringTextInputFormatter.digitsOnly],
                decoration: InputDecoration(labelText: l.ln_tenure),
              ),
              TextField(
                key: const Key('loan-moratorium'),
                controller: moratorium,
                keyboardType: TextInputType.number,
                inputFormatters: [FilteringTextInputFormatter.digitsOnly],
                decoration: InputDecoration(labelText: l.ln_moratorium),
              ),
              const SizedBox(height: Tokens.sm),
              Align(
                alignment: AlignmentDirectional.centerStart,
                child: DateButton(label: l.ln_startOn, value: start, onPicked: (v) => set(() => start = v)),
              ),
              TextField(
                key: const Key('loan-purpose'),
                controller: purpose,
                decoration: InputDecoration(labelText: l.ln_purpose),
              ),
              const SizedBox(height: Tokens.sm),
              Align(
                alignment: AlignmentDirectional.centerStart,
                child: TextButton.icon(
                  key: const Key('loan-preview'),
                  icon: const Icon(Icons.calculate_outlined),
                  label: Text(l.ln_preview),
                  onPressed: doPreview,
                ),
              ),
              // plain text, not AmountRow: a dialog sizes by intrinsics, which a LayoutBuilder cannot give
              if (preview != null && first != null)
                Padding(
                  padding: const EdgeInsets.only(top: Tokens.xs),
                  child: Text(
                    '${l.ln_installment}: ${bookMoney(ref, c, (first['principal'] as num) + (first['interest'] as num))}\n'
                    '${l.ln_totalInterest}: ${bookMoney(ref, c, preview!['total_interest'] as num)}',
                    key: const Key('loan-preview-result'),
                    style: Theme.of(c).textTheme.titleSmall,
                  ),
                ),
              if (err != null)
                Padding(
                  padding: const EdgeInsets.only(top: Tokens.sm),
                  child: Text(err!, key: const Key('loan-error')),
                ),
            ],
          ),
          actions: [
            TextButton(onPressed: () => Navigator.pop(c), child: Text(l.cancel)),
            FilledButton(
              key: const Key('loan-save'),
              onPressed: () async {
                if (lender == null) {
                  set(() => err = l.ln_errLender);
                  return;
                }
                final repo = ref.read(loansRepositoryProvider);
                final body = {...terms(), 'lender_id': lender, 'kind': kind, 'purpose': purpose.text.trim()};
                try {
                  final row = loan == null
                      ? await repo.createLoan(body)
                      : await repo.updateLoan(loan['id'] as String, {...body, 'version': loan['version']});
                  if (c.mounted) Navigator.pop(c, row);
                } catch (e) {
                  set(() => err = loanError(l, e));
                }
              },
              child: Text(l.save),
            ),
          ],
        );
      },
    ),
  );
}

/// Money received from the lender (in) or a repayment (out); a repayment can be a prepayment that
/// re-schedules the rest (fewer months, or a smaller installment).
Future<bool> showLoanPaymentForm(BuildContext context, WidgetRef ref, Json loan, String direction) async {
  final l = AppLocalizations.of(context);
  final suggested = direction == 'in'
      ? (loan['principal'] as num? ?? 0) - (loan['disbursed'] as num? ?? 0)
      : ((loan['overdue_amount'] as num? ?? 0) > 0 ? loan['overdue_amount'] : loan['next_due_amount']) as num? ?? 0;
  final amount = TextEditingController(text: suggested > 0 ? suggested.toStringAsFixed(2) : '');
  var date = ymd(DateTime.now());
  var method = 'bank';
  var prepay = false;
  var reschedule = 'tenure';
  String? err;
  final ok = await showDialog<bool>(
    context: context,
    builder: (c) => StatefulBuilder(
      builder: (c, set) => AlertDialog(
        title: Text(direction == 'in' ? l.ln_receive : l.ln_repay),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            TextField(
              key: const Key('loanpay-amount'),
              controller: amount,
              keyboardType: const TextInputType.numberWithOptions(decimal: true),
              inputFormatters: [_num],
              decoration: InputDecoration(labelText: l.ln_amount),
            ),
            const SizedBox(height: Tokens.sm),
            Align(
              alignment: AlignmentDirectional.centerStart,
              child: DateButton(label: l.ln_date, value: date, onPicked: (v) => set(() => date = v)),
            ),
            DropdownButtonFormField<String>(
              key: const Key('loanpay-method'),
              isExpanded: true,
              initialValue: method,
              decoration: InputDecoration(labelText: l.ln_payMethod),
              items: [
                DropdownMenuItem(value: 'cash', child: Text(l.ln_pm_cash)),
                DropdownMenuItem(value: 'bank', child: Text(l.ln_pm_bank)),
                DropdownMenuItem(value: 'upi', child: Text(l.ln_pm_upi)),
                DropdownMenuItem(value: 'cheque', child: Text(l.ln_pm_cheque)),
              ],
              onChanged: (v) => set(() => method = v ?? method),
            ),
            if (direction == 'out') ...[
              SwitchListTile(
                key: const Key('loanpay-prepay'),
                contentPadding: EdgeInsets.zero,
                title: Text(l.ln_prepay),
                subtitle: Text(l.ln_prepayHint),
                value: prepay,
                onChanged: (v) => set(() => prepay = v),
              ),
              if (prepay)
                RadioGroup<String>(
                  groupValue: reschedule,
                  onChanged: (v) => set(() => reschedule = v ?? reschedule),
                  child: Column(
                    children: [
                      RadioListTile<String>(
                        key: const Key('loanpay-tenure'),
                        contentPadding: EdgeInsets.zero,
                        value: 'tenure',
                        title: Text(l.ln_fewerMonths),
                      ),
                      RadioListTile<String>(
                        key: const Key('loanpay-emi'),
                        contentPadding: EdgeInsets.zero,
                        value: 'emi',
                        title: Text(l.ln_smallerInstallment),
                      ),
                    ],
                  ),
                ),
            ],
            if (err != null)
              Padding(
                padding: const EdgeInsets.only(top: Tokens.sm),
                child: Text(err!, key: const Key('loanpay-error')),
              ),
          ],
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(c, false), child: Text(l.cancel)),
          FilledButton(
            key: const Key('loanpay-save'),
            onPressed: () async {
              final a = _parse(amount);
              if (a == null || a <= 0) {
                set(() => err = l.ln_errAmount);
                return;
              }
              try {
                await ref
                    .read(loansRepositoryProvider)
                    .loanPayment(
                      loanId: loan['id'] as String,
                      lenderId: loan['lender_id'] as String,
                      direction: direction,
                      amount: a,
                      date: date,
                      method: method,
                      prepay: prepay,
                      reschedule: reschedule,
                    );
                if (c.mounted) Navigator.pop(c, true);
              } catch (e) {
                set(() => err = loanError(l, e));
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

/// Add or edit a finance record (insurance, subsidy, scheme, tax); edit also offers delete.
Future<bool> showFinanceForm(BuildContext context, WidgetRef ref, Json? r) async {
  final l = AppLocalizations.of(context);
  var kind = r?['kind'] as String? ?? 'insurance';
  var status = r?['status'] as String? ?? 'active';
  String? provider = r?['provider_id'] as String?;
  String? start = r?['start_on'] as String?;
  String? end = r?['end_on'] as String?;
  String? due = r?['due_on'] as String?;
  final title = TextEditingController(text: r?['title'] as String? ?? '');
  final refNo = TextEditingController(text: r?['ref_no'] as String? ?? '');
  final amount = TextEditingController(text: r?['amount'] == null ? '' : '${r!['amount']}');
  final premium = TextEditingController(text: r?['premium'] == null ? '' : '${r!['premium']}');
  final notes = TextEditingController(text: r?['notes'] as String? ?? '');
  String? err;
  Widget dateRow(StateSetter set, String label, String? v, ValueChanged<String?> on, Key key) => Row(
    children: [
      Expanded(
        child: Align(
          alignment: AlignmentDirectional.centerStart,
          child: DateButton(key: key, label: label, value: v ?? '—', onPicked: (x) => set(() => on(x))),
        ),
      ),
      if (v != null)
        IconButton(tooltip: l.ln_clear, icon: const Icon(Icons.clear), onPressed: () => set(() => on(null))),
    ],
  );
  final ok = await showDialog<bool>(
    context: context,
    builder: (c) => StatefulBuilder(
      builder: (c, set) => AlertDialog(
        title: Text(r == null ? l.ln_addRecord : l.ln_editRecord),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            DropdownButtonFormField<String>(
              key: const Key('finance-kind'),
              isExpanded: true,
              initialValue: kind,
              decoration: InputDecoration(labelText: l.ln_kind),
              items: [for (final k in financeKinds) DropdownMenuItem(value: k, child: Text(financeKindLabel(l, k)))],
              onChanged: (v) => set(() => kind = v ?? kind),
            ),
            TextField(
              key: const Key('finance-title'),
              controller: title,
              decoration: InputDecoration(labelText: l.ln_recordTitle),
            ),
            PartyField(
              key: const ValueKey('finance-provider'),
              kinds: const ['insurer', 'government', 'lender'],
              label: l.ln_provider,
              value: provider,
              onChanged: (v) => set(() => provider = v),
            ),
            TextField(
              key: const Key('finance-ref'),
              controller: refNo,
              decoration: InputDecoration(labelText: l.ln_refNo),
            ),
            TextField(
              key: const Key('finance-amount'),
              controller: amount,
              keyboardType: const TextInputType.numberWithOptions(decimal: true),
              inputFormatters: [_num],
              decoration: InputDecoration(labelText: l.ln_recordAmount),
            ),
            if (kind == 'insurance')
              TextField(
                key: const Key('finance-premium'),
                controller: premium,
                keyboardType: const TextInputType.numberWithOptions(decimal: true),
                inputFormatters: [_num],
                decoration: InputDecoration(labelText: l.ln_premium),
              ),
            const SizedBox(height: Tokens.sm),
            dateRow(set, l.ln_startOn, start, (v) => start = v, const Key('finance-start')),
            dateRow(set, l.ln_endOn, end, (v) => end = v, const Key('finance-end')),
            dateRow(set, l.ln_dueOnLabel, due, (v) => due = v, const Key('finance-due')),
            DropdownButtonFormField<String>(
              key: const Key('finance-status'),
              isExpanded: true,
              initialValue: status,
              decoration: InputDecoration(labelText: l.ln_status),
              items: [
                for (final s in financeStatuses) DropdownMenuItem(value: s, child: Text(financeStatusLabel(l, s))),
              ],
              onChanged: (v) => set(() => status = v ?? status),
            ),
            TextField(
              key: const Key('finance-notes'),
              controller: notes,
              maxLines: 3,
              minLines: 1,
              decoration: InputDecoration(labelText: l.ln_notes),
            ),
            if (err != null)
              Padding(
                padding: const EdgeInsets.only(top: Tokens.sm),
                child: Text(err!, key: const Key('finance-error')),
              ),
          ],
        ),
        actions: [
          if (r != null)
            TextButton(
              key: const Key('finance-delete'),
              onPressed: () async {
                try {
                  await ref.read(loansRepositoryProvider).deleteFinance(r['id'] as String);
                  if (c.mounted) Navigator.pop(c, true);
                } catch (e) {
                  set(() => err = loanError(l, e));
                }
              },
              child: Text(l.delete),
            ),
          TextButton(onPressed: () => Navigator.pop(c, false), child: Text(l.cancel)),
          FilledButton(
            key: const Key('finance-save'),
            onPressed: () async {
              if (title.text.trim().isEmpty) {
                set(() => err = l.ln_errTitle);
                return;
              }
              final body = {
                'kind': kind,
                'title': title.text.trim(),
                'provider_id': provider,
                'ref_no': refNo.text.trim(),
                'amount': _parse(amount),
                'premium': kind == 'insurance' ? _parse(premium) : null,
                'start_on': start,
                'end_on': end,
                'due_on': due,
                'status': status,
                'notes': notes.text.trim(),
              };
              final repo = ref.read(loansRepositoryProvider);
              try {
                if (r == null) {
                  await repo.createFinance(body);
                } else {
                  await repo.updateFinance(r['id'] as String, {...body, 'version': r['version']});
                }
                if (c.mounted) Navigator.pop(c, true);
              } catch (e) {
                set(() => err = loanError(l, e));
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
