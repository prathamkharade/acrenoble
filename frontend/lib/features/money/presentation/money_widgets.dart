import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/access/org_access.dart';
import '../../../core/format/org_format.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../data/money_repository.dart';

/// Amount in the org's currency (falls back to a plain number while the format loads).
String moneyText(WidgetRef ref, BuildContext context, num v) {
  final f = ref.watch(orgFormatProvider).value;
  final lang = Localizations.localeOf(context).languageCode;
  return f == null ? v.toStringAsFixed(v == v.roundToDouble() ? 0 : 2) : f.money(v, uiLocale: lang, decimals: 0);
}

String ledgerKindLabel(AppLocalizations l, String k) => switch (k) {
  'advance' => l.ledger_advance,
  'loan' => l.ledger_loan,
  'wage_earned' => l.ledger_wage_earned,
  'bonus' => l.ledger_bonus,
  'deduction' => l.ledger_deduction,
  'repayment' => l.ledger_repayment,
  'wage_paid' => l.ledger_wage_paid,
  'adjustment' => l.ledger_adjustment,
  _ => k,
};

String attLabel(AppLocalizations l, String s) => switch (s) {
  'present' => l.att_present,
  'half' => l.att_half,
  'absent' => l.att_absent,
  'leave' => l.att_leave,
  'off' => l.att_off,
  _ => s,
};

/// Balance badge: arrow + text, never colour alone (RULES §14). Positive = the worker owes the farm.
class BalanceChip extends ConsumerWidget {
  const BalanceChip({super.key, required this.balance});
  final num balance;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    if (!ref.watch(seeMoneyProvider)) return const SizedBox.shrink();
    if (balance.abs() < 0.005) return Text(l.nothingOwed, style: Theme.of(context).textTheme.bodySmall);
    final owes = balance > 0;
    final amount = moneyText(ref, context, balance.abs());
    return Chip(
      avatar: Icon(owes ? Icons.call_received : Icons.call_made, size: 18),
      label: Text(owes ? l.workerOwes(amount) : l.farmOwes(amount)),
    );
  }
}

void showMoneyError(BuildContext context, Object e) =>
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));

/// Amount + method (+ category for expenses) + notes. Returns the request body or null.
Future<Map<String, dynamic>?> showAmountDialog(
  BuildContext context, {
  required String title,
  List<MoneyLookup>? categories,
  bool settleOption = false,
  num? initialAmount,
}) {
  final l = AppLocalizations.of(context);
  final amount = TextEditingController(
    text: initialAmount == null || initialAmount <= 0
        ? ''
        : initialAmount.toStringAsFixed(initialAmount == initialAmount.roundToDouble() ? 0 : 2),
  );
  final notes = TextEditingController();
  String? method = 'cash';
  String? category;
  var settle = false;
  return showDialog<Map<String, dynamic>>(
    context: context,
    builder: (dc) => StatefulBuilder(
      builder: (dc, set) {
        final value = double.tryParse(amount.text.trim());
        final ok = value != null && value > 0 && (categories == null || category != null);
        return AlertDialog(
          title: Text(title),
          scrollable: true,
          content: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              TextField(
                key: const Key('money-amount'),
                controller: amount,
                autofocus: true,
                keyboardType: const TextInputType.numberWithOptions(decimal: true),
                inputFormatters: [FilteringTextInputFormatter.allow(RegExp(r'[0-9.]'))],
                decoration: InputDecoration(labelText: l.amount),
                onChanged: (_) => set(() {}),
              ),
              if (categories != null)
                DropdownButtonFormField<String>(
                  key: const Key('money-category'),
                  initialValue: category,
                  isExpanded: true,
                  decoration: InputDecoration(labelText: l.category),
                  items: [for (final c in categories) DropdownMenuItem(value: c.id, child: Text(c.label))],
                  onChanged: (v) => set(() => category = v),
                ),
              DropdownButtonFormField<String>(
                initialValue: method,
                decoration: InputDecoration(labelText: l.paymentMethod),
                items: [
                  DropdownMenuItem(value: 'cash', child: Text(l.methodCash)),
                  const DropdownMenuItem(value: 'upi', child: Text('UPI')),
                  DropdownMenuItem(value: 'bank', child: Text(l.methodBank)),
                ],
                onChanged: (v) => set(() => method = v),
              ),
              TextField(controller: notes, decoration: InputDecoration(labelText: l.notesNoNames)),
              if (settleOption)
                CheckboxListTile(
                  contentPadding: EdgeInsets.zero,
                  value: settle,
                  title: Text(l.settleAll),
                  onChanged: (v) => set(() => settle = v ?? false),
                ),
            ],
          ),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(), child: Text(l.cancel)),
            FilledButton(
              key: const Key('money-save'),
              onPressed: !ok
                  ? null
                  : () => Navigator.of(dc).pop({
                      'amount': value,
                      'method': ?method,
                      'category': ?category,
                      if (notes.text.trim().isNotEmpty) 'notes': notes.text.trim(),
                      if (settle) 'settle_all': true,
                    }),
              child: Text(l.save),
            ),
          ],
        );
      },
    ),
  );
}
