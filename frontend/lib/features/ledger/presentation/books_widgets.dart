import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/format/org_format.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';

/// Shared bits of the Books screens.

extension EmptyNull on String {
  String? get ifEmptyNull => isEmpty ? null : this;
}

/// A JSON list of objects.
List<Map<String, dynamic>> rowsOf(Object? v) =>
    ((v as List<Object?>?) ?? const []).map((e) => (e as Map<Object?, Object?>).cast<String, dynamic>()).toList();

String ymd(DateTime d) =>
    '${d.year.toString().padLeft(4, '0')}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';

/// 1 April of the Indian financial year that contains [d].
DateTime fyStart(DateTime d) => DateTime(d.month < 4 ? d.year - 1 : d.year, 4, 1);

/// Amount with 2 decimals in the org's currency.
String bookMoney(WidgetRef ref, BuildContext context, num v) {
  final f = ref.watch(orgFormatProvider).value;
  final lang = Localizations.localeOf(context).languageCode;
  return f == null ? v.toStringAsFixed(2) : f.money(v, uiLocale: lang, decimals: 2);
}

String accountTypeLabel(AppLocalizations l, String t) => switch (t) {
  'asset' => l.bk_type_asset,
  'liability' => l.bk_type_liability,
  'equity' => l.bk_type_equity,
  'income' => l.bk_type_income,
  'expense' => l.bk_type_expense,
  _ => t,
};

String sourceLabel(AppLocalizations l, String s) => switch (s) {
  'purchases' => l.bk_src_purchases,
  'sales' => l.bk_src_sales,
  'sale_returns' => l.bk_src_sale_returns,
  'payments' => l.bk_src_payments,
  'expenses' => l.bk_src_expenses,
  'worker_ledger' => l.bk_src_worker_ledger,
  'stock_moves' => l.bk_src_stock_moves,
  'assets' => l.bk_src_assets,
  'journal' => l.bk_src_journal,
  _ => s,
};

/// Error text for the books: the closed-period refusal is said in the user's language.
String bookError(AppLocalizations l, Object e) {
  final x = ApiException.from(e);
  return x.code == 'period_locked' ? l.bk_periodLocked : x.message;
}

void showBookError(BuildContext context, Object e) =>
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(bookError(AppLocalizations.of(context), e))));

/// A date button (label + value) that opens a date picker.
class DateButton extends StatelessWidget {
  const DateButton({super.key, required this.label, required this.value, required this.onPicked});
  final String label;
  final String value;
  final ValueChanged<String> onPicked;

  @override
  Widget build(BuildContext context) {
    final now = DateTime.now();
    return OutlinedButton.icon(
      icon: const Icon(Icons.event_outlined),
      label: Text('$label: $value'),
      style: OutlinedButton.styleFrom(minimumSize: const Size(0, Tokens.touch)),
      onPressed: () async {
        final d = await showDatePicker(
          context: context,
          initialDate: DateTime.tryParse(value) ?? now,
          firstDate: DateTime(2000),
          lastDate: DateTime(now.year + 5),
        );
        if (d != null) onPicked(ymd(d));
      },
    );
  }
}

/// One amount row of a report: label left, amount right; tappable when [onTap] is given.
class AmountRow extends ConsumerWidget {
  const AmountRow({super.key, required this.label, required this.amount, this.sub, this.onTap, this.strong = false});
  final String label;
  final num amount;
  final String? sub;
  final VoidCallback? onTap;
  final bool strong;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final theme = Theme.of(context);
    final style = strong ? theme.textTheme.titleMedium : theme.textTheme.bodyLarge;
    // Not a ListTile: a long amount as `trailing` can take the whole row on a small phone with large text.
    // The label wraps; the amount gets at most 45 % of the row and shrinks to fit, never cut.
    return InkWell(
      onTap: onTap,
      child: ConstrainedBox(
        constraints: const BoxConstraints(minHeight: Tokens.touch),
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: Tokens.md, vertical: Tokens.sm),
          child: LayoutBuilder(
            builder: (c, box) => Row(
              children: [
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(label, style: style, overflow: TextOverflow.ellipsis, maxLines: 3),
                      if (sub != null)
                        Text(sub!, style: theme.textTheme.bodyMedium, maxLines: 3, overflow: TextOverflow.ellipsis),
                    ],
                  ),
                ),
                const SizedBox(width: Tokens.sm),
                ConstrainedBox(
                  constraints: BoxConstraints(maxWidth: box.maxWidth * 0.45),
                  child: FittedBox(
                    fit: BoxFit.scaleDown,
                    alignment: Alignment.centerRight,
                    child: Text(bookMoney(ref, context, amount), style: style),
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// Section heading inside a report.
class ReportHeading extends StatelessWidget {
  const ReportHeading(this.text, {super.key});
  final String text;

  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.md, Tokens.md, Tokens.xs),
    child: Text(text, style: Theme.of(context).textTheme.titleSmall),
  );
}
