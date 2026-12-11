import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../ledger/presentation/books_widgets.dart';
import '../application/stock_controllers.dart';
import '../data/procurement_repository.dart';
import '../data/stock_repository.dart';
import 'procurement_forms.dart';
import 'purchase_page.dart' show fmtQ;
import 'stock_forms.dart';
import 'stock_page.dart' show purchaseStatusLabel;

String quoteStatusLabel(AppLocalizations l, String s) => switch (s) {
  'received' => l.pc_quoteStatus_received,
  'awarded' => l.pc_quoteStatus_awarded,
  'lost' => l.pc_quoteStatus_lost,
  _ => s,
};

/// "Score 4.2 (3 reviews)" or "Not enough reviews" from a party's `score` object.
String scoreText(AppLocalizations l, Object? score) {
  final s = score as Map<String, dynamic>?;
  if (s == null || s['score'] == null) return l.pc_scoreNone;
  return l.pc_score((s['score'] as num).toStringAsFixed(1), '${s['reviews']}');
}

/// One RFQ (M13-B3): its lines, the suppliers asked (with their score), the quotes received and the comparison —
/// per line, each quote's landed cost per unit (price + tax + the freight shared by line value), the best one
/// marked by an icon and the word, never colour alone; the lowest landed total; Award (a non-lowest quote needs
/// a reason) → purchase order.
class RFQPage extends ConsumerWidget {
  const RFQPage({super.key, required this.rfqId});
  final String rfqId;

  String get _path => '/v1/rfqs/$rfqId';

  void _reload(WidgetRef ref) {
    ref.invalidate(procurementRowProvider(_path));
    ref.invalidate(stockListProvider('/v1/rfqs'));
    ref.invalidate(stockListProvider('/v1/purchase-requests'));
    ref.invalidate(stockListProvider('/v1/purchases'));
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final data = ref.watch(procurementRowProvider(_path));
    final canEdit = ref.watch(canProvider('purchases.edit'));
    final seeMoney = ref.watch(seeMoneyProvider);
    final r = data.value;
    final open = r?['status'] == 'open';
    return Scaffold(
      appBar: AppBar(
        title: Text(r == null ? l.pc_rfqs : '${r['no']}'),
        actions: [
          if (r != null && open && canEdit)
            IconButton(
              key: const Key('rfq-edit'),
              tooltip: l.pc_editRFQ,
              icon: const Icon(Icons.edit_outlined),
              onPressed: () async {
                final id = await context.push<String>('/settings/stock/rfq-form?id=$rfqId');
                if (id != null) _reload(ref);
              },
            ),
          if (r != null && open && canEdit && rowsOf(r['purchases']).isEmpty)
            IconButton(
              key: const Key('rfq-cancel'),
              tooltip: l.pc_cancelRFQ,
              icon: const Icon(Icons.block),
              onPressed: () async {
                try {
                  await ref.read(procurementRepositoryProvider).cancelRFQ(rfqId);
                } catch (e) {
                  if (context.mounted) showStockError(context, e);
                }
                _reload(ref);
              },
            ),
        ],
      ),
      floatingActionButton: r != null && open && canEdit && seeMoney
          ? FloatingActionButton.extended(
              key: const Key('rfq-add-quote'),
              heroTag: null,
              icon: const Icon(Icons.request_quote_outlined),
              label: Text(l.pc_addQuote),
              onPressed: () async {
                if (await showQuoteForm(context, ref, r, null)) _reload(ref);
              },
            )
          : null,
      body: data.when(
        loading: () => const Center(child: CircularProgressIndicator()),
        error: (e, _) => EmptyState(icon: Icons.cloud_off, title: '$e'),
        data: (j) {
          final lines = rowsOf(j['lines']);
          final quotes = rowsOf(j['quotes']);
          final pos = rowsOf(j['purchases']);
          return ContentWidth(
            child: RefreshIndicator(
              onRefresh: () async => _reload(ref),
              child: ListView(
                key: const Key('rfq-page'),
                padding: const EdgeInsets.only(bottom: 96),
                children: [
                  if (j['_offline'] == true) ListTile(leading: const Icon(Icons.cloud_off), title: Text(l.pc_offline)),
                  ListTile(
                    title: Text('${j['title'] ?? ''}'.isEmpty ? '${j['no']}' : '${j['title']}'),
                    subtitle: Text(
                      [
                        rfqStatusLabel(l, '${j['status']}'),
                        if (j['due_on'] != null) '${l.pc_dueOn}: ${j['due_on']}',
                        if (j['request_no'] != null) '${j['request_no']}',
                      ].join(' · '),
                    ),
                  ),
                  ReportHeading(l.pc_suppliers),
                  for (final p in rowsOf(j['parties']))
                    ListTile(
                      dense: true,
                      leading: Icon(p['quoted'] == true ? Icons.mark_email_read_outlined : Icons.mail_outline),
                      title: Text('${p['name']}'),
                      subtitle: Text([if (p['quoted'] == true) l.pc_quoted, scoreText(l, p['score'])].join(' · ')),
                    ),
                  ReportHeading(l.pc_comparison),
                  if (quotes.isEmpty)
                    ListTile(title: Text(l.pc_noQuotes))
                  else
                    for (final ln in lines) _LineCompare(line: ln, quotes: quotes, seeMoney: seeMoney),
                  if (quotes.isNotEmpty) ReportHeading(l.pc_quotes),
                  for (final q in quotes)
                    _QuoteCard(
                      quote: q,
                      rfq: j,
                      canEdit: canEdit && open && seeMoney,
                      seeMoney: seeMoney,
                      onChanged: () => _reload(ref),
                    ),
                  if (pos.isNotEmpty) ReportHeading(l.pc_orders),
                  for (final p in pos)
                    ListTile(
                      key: Key('rfq-po-${p['id']}'),
                      leading: const Icon(Icons.receipt_long_outlined),
                      title: Text('${p['po_no'] ?? p['party_name']}'),
                      subtitle: Text('${p['party_name']} · ${purchaseStatusLabel(l, '${p['status']}')}'),
                      trailing: const Icon(Icons.chevron_right),
                      onTap: () => context.push('/settings/stock/po/${p['id']}'),
                    ),
                ],
              ),
            ),
          );
        },
      ),
    );
  }
}

/// One RFQ line: each quote's landed cost per unit; the best is marked with a star icon and the word.
class _LineCompare extends ConsumerWidget {
  const _LineCompare({required this.line, required this.quotes, required this.seeMoney});
  final Map<String, dynamic> line;
  final List<Map<String, dynamic>> quotes;
  final bool seeMoney;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final theme = Theme.of(context);
    return Card(
      key: Key('cmp-${line['id']}'),
      margin: const EdgeInsets.symmetric(horizontal: Tokens.md, vertical: Tokens.xs),
      child: Padding(
        padding: const EdgeInsets.all(Tokens.md),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              '${line['item_name']} · ${fmtQ(line['qty'])} ${line['unit'] ?? ''}',
              style: theme.textTheme.titleSmall,
            ),
            for (final q in quotes)
              () {
                final ql = rowsOf(q['lines']).where((x) => x['rfq_line_id'] == line['id']).firstOrNull;
                final best = ql?['best'] == true;
                final awarded = ql?['awarded'] == true;
                return Padding(
                  padding: const EdgeInsets.only(top: Tokens.xs),
                  child: Row(
                    children: [
                      Icon(awarded ? Icons.check_circle : (best ? Icons.star : Icons.remove), size: 18),
                      const SizedBox(width: Tokens.xs),
                      Expanded(
                        child: Text(
                          [
                            '${q['party_name']}',
                            if (awarded) l.pc_quoteStatus_awarded else if (best) l.pc_best,
                          ].join(' · '),
                          overflow: TextOverflow.ellipsis,
                          maxLines: 2,
                          style: best ? theme.textTheme.bodyMedium?.copyWith(fontWeight: FontWeight.w600) : null,
                        ),
                      ),
                      const SizedBox(width: Tokens.sm),
                      Flexible(
                        child: FittedBox(
                          fit: BoxFit.scaleDown,
                          alignment: AlignmentDirectional.centerEnd,
                          child: Text(
                            !seeMoney
                                ? ''
                                : ql == null
                                ? l.pc_notQuoted
                                : '${bookMoney(ref, context, ql['landed_unit'] as num)} / ${line['unit'] ?? ''}',
                          ),
                        ),
                      ),
                    ],
                  ),
                );
              }(),
          ],
        ),
      ),
    );
  }
}

class _QuoteCard extends ConsumerWidget {
  const _QuoteCard({
    required this.quote,
    required this.rfq,
    required this.canEdit,
    required this.seeMoney,
    required this.onChanged,
  });
  final Map<String, dynamic> quote, rfq;
  final bool canEdit, seeMoney;
  final VoidCallback onChanged;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final q = quote;
    final awardable =
        canEdit &&
        rowsOf(q['lines']).any((x) => x['awarded'] != true) &&
        rowsOf(
          rfq['lines'],
        ).any((ln) => ln['awarded_quote_id'] == null && rowsOf(q['lines']).any((x) => x['rfq_line_id'] == ln['id']));
    return Card(
      key: Key('quote-${q['party_name']}'),
      margin: const EdgeInsets.symmetric(horizontal: Tokens.md, vertical: Tokens.xs),
      child: Padding(
        padding: const EdgeInsets.all(Tokens.md),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Expanded(child: Text('${q['party_name']}', style: Theme.of(context).textTheme.titleSmall)),
                if (q['lowest'] == true) Chip(avatar: const Icon(Icons.star, size: 18), label: Text(l.pc_lowest)),
              ],
            ),
            Text(
              [
                quoteStatusLabel(l, '${q['status']}'),
                '${l.pc_quotedOn}: ${q['quoted_on']}',
                if (q['valid_until'] != null) '${l.pc_validUntil}: ${q['valid_until']}',
                if (q['expired'] == true) l.pc_expired,
                '${l.pc_deliveryDays}: ${q['delivery_days']}',
                if ('${q['terms'] ?? ''}'.isNotEmpty) '${q['terms']}',
              ].join(' · '),
            ),
            if (seeMoney && q['landed_total'] != null) ...[
              AmountRow(label: l.pc_freight, amount: q['freight'] as num? ?? 0),
              AmountRow(
                key: Key('quote-total-${q['party_name']}'),
                label: l.pc_landedTotal,
                amount: q['landed_total'] as num,
                strong: true,
              ),
            ],
            if (canEdit)
              Wrap(
                spacing: Tokens.sm,
                children: [
                  if (awardable)
                    FilledButton(
                      key: Key('quote-award-${q['party_name']}'),
                      style: FilledButton.styleFrom(minimumSize: const Size(0, Tokens.touch)),
                      onPressed: () async {
                        final id = await showAwardDialog(context, ref, rfq, q);
                        if (id == null) return;
                        onChanged();
                        if (context.mounted) await context.push('/settings/stock/po/$id');
                      },
                      child: Text(l.pc_award),
                    ),
                  if (q['status'] != 'awarded') ...[
                    TextButton(
                      key: Key('quote-edit-${q['party_name']}'),
                      onPressed: () async {
                        if (await showQuoteForm(context, ref, rfq, q)) onChanged();
                      },
                      child: Text(l.edit),
                    ),
                    TextButton(
                      onPressed: () async {
                        final ok = await showDialog<bool>(
                          context: context,
                          builder: (c) => AlertDialog(
                            content: Text(l.pc_deleteQuoteQ),
                            actions: [
                              TextButton(onPressed: () => Navigator.pop(c, false), child: Text(l.cancel)),
                              FilledButton(onPressed: () => Navigator.pop(c, true), child: Text(l.delete)),
                            ],
                          ),
                        );
                        if (ok != true) return;
                        try {
                          await ref.read(procurementRepositoryProvider).deleteQuote('${q['id']}');
                        } catch (e) {
                          if (context.mounted) showStockError(context, e);
                        }
                        onChanged();
                      },
                      child: Text(l.delete),
                    ),
                  ],
                ],
              ),
          ],
        ),
      ),
    );
  }
}

final _num = FilteringTextInputFormatter.allow(RegExp(r'[0-9.,]'));

/// Enter or correct a supplier's quote: supplier (new only), dates, delivery days, terms, freight and, per RFQ
/// line, price before tax and tax %. A line left without a price is "not quoted". True when saved.
Future<bool> showQuoteForm(
  BuildContext context,
  WidgetRef ref,
  Map<String, dynamic> rfq,
  Map<String, dynamic>? quote,
) async {
  final l = AppLocalizations.of(context);
  final lines = rowsOf(rfq['lines']);
  final have = {for (final x in rowsOf(quote?['lines'])) '${x['rfq_line_id']}': x};
  String txt(Object? v) => v == null ? '' : '$v';
  final price = [for (final ln in lines) TextEditingController(text: txt(have['${ln['id']}']?['price']))];
  final tax = [for (final ln in lines) TextEditingController(text: txt(have['${ln['id']}']?['tax_pct'] ?? 0))];
  final freight = TextEditingController(text: txt(quote?['freight']));
  final days = TextEditingController(text: txt(quote?['delivery_days']));
  final terms = TextEditingController(text: txt(quote?['terms']));
  var valid = quote?['valid_until'] as String?;
  String? party = quote?['party_id'] as String?, error;
  List<LookupOption> sups = const [];
  if (quote == null) {
    try {
      sups = await ref.read(stockRepositoryProvider).parties(kind: 'supplier');
    } catch (e) {
      if (context.mounted) showStockError(context, e);
      return false;
    }
    final invited = rowsOf(rfq['parties']);
    party = invited.where((p) => p['quoted'] != true).firstOrNull?['party_id'] as String?;
    for (final p in invited) {
      if (!sups.any((s) => s.id == p['party_id'])) sups = [...sups, LookupOption('${p['party_id']}', '${p['name']}')];
    }
  }
  if (!context.mounted) return false;
  final ok = await showDialog<bool>(
    context: context,
    builder: (dc) => StatefulBuilder(
      builder: (dc, set) => AlertDialog(
        title: Text(quote == null ? l.pc_addQuote : '${l.pc_editQuote} · ${quote['party_name']}'),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            if (quote == null)
              DropdownButtonFormField<String>(
                key: const Key('quote-party'),
                initialValue: party,
                isExpanded: true,
                decoration: InputDecoration(labelText: l.partyKind_supplier),
                items: [
                  for (final s in sups)
                    DropdownMenuItem(
                      value: s.id,
                      child: Text(s.label, overflow: TextOverflow.ellipsis),
                    ),
                ],
                onChanged: (v) => set(() => party = v),
              ),
            Text(l.pc_quoteLinesHint, style: Theme.of(dc).textTheme.bodySmall),
            for (final (i, ln) in lines.indexed) ...[
              const SizedBox(height: Tokens.sm),
              Text('${ln['item_name']} · ${fmtQ(ln['qty'])} ${ln['unit'] ?? ''}'),
              Wrap(
                spacing: Tokens.sm,
                children: [
                  SizedBox(
                    width: 130,
                    child: TextField(
                      key: Key('quote-price-$i'),
                      controller: price[i],
                      inputFormatters: [_num],
                      keyboardType: const TextInputType.numberWithOptions(decimal: true),
                      decoration: InputDecoration(labelText: l.pricePerUnit),
                    ),
                  ),
                  SizedBox(
                    width: 90,
                    child: TextField(
                      key: Key('quote-tax-$i'),
                      controller: tax[i],
                      inputFormatters: [_num],
                      keyboardType: const TextInputType.numberWithOptions(decimal: true),
                      decoration: InputDecoration(labelText: l.taxPct),
                    ),
                  ),
                ],
              ),
            ],
            const SizedBox(height: Tokens.sm),
            Wrap(
              spacing: Tokens.sm,
              children: [
                SizedBox(
                  width: 130,
                  child: TextField(
                    key: const Key('quote-freight'),
                    controller: freight,
                    inputFormatters: [_num],
                    keyboardType: const TextInputType.numberWithOptions(decimal: true),
                    decoration: InputDecoration(labelText: l.pc_freight),
                  ),
                ),
                SizedBox(
                  width: 130,
                  child: TextField(
                    key: const Key('quote-days'),
                    controller: days,
                    inputFormatters: [FilteringTextInputFormatter.digitsOnly],
                    keyboardType: TextInputType.number,
                    decoration: InputDecoration(labelText: l.pc_deliveryDays),
                  ),
                ),
              ],
            ),
            Align(
              alignment: AlignmentDirectional.centerStart,
              child: DateButton(label: l.pc_validUntil, value: valid ?? '—', onPicked: (d) => set(() => valid = d)),
            ),
            TextField(
              controller: terms,
              maxLength: 500,
              decoration: InputDecoration(labelText: l.pc_terms),
            ),
            if (error != null) Text(error!, style: TextStyle(color: Theme.of(dc).colorScheme.error)),
          ],
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(dc, false), child: Text(l.cancel)),
          FilledButton(
            key: const Key('quote-save'),
            onPressed: () async {
              final body = [
                for (final (i, ln) in lines.indexed)
                  if (parseNum(price[i].text) case final p?)
                    {'rfq_line_id': ln['id'], 'price': p, 'tax_pct': parseNum(tax[i].text) ?? 0},
              ];
              if (body.isEmpty || party == null) {
                set(() => error = party == null ? l.pc_pickSuppliers : l.pc_needsLines);
                return;
              }
              try {
                await ref.read(procurementRepositoryProvider).saveQuote(quote?['id'] as String?, {
                  if (quote == null) ...{'rfq_id': rfq['id'], 'party_id': party},
                  'lines': body,
                  'freight': parseNum(freight.text) ?? 0,
                  'delivery_days': int.tryParse(days.text) ?? 0,
                  'valid_until': valid,
                  'terms': terms.text.trim(),
                  if (quote != null) 'version': quote['version'],
                });
                if (dc.mounted) Navigator.pop(dc, true);
              } catch (e) {
                if (dc.mounted) showStockError(dc, e);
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

/// Award a quote: the lowest needs nothing more; any line where it is not the best needs a reason. Returns the
/// new purchase's id.
Future<String?> showAwardDialog(
  BuildContext context,
  WidgetRef ref,
  Map<String, dynamic> rfq,
  Map<String, dynamic> quote,
) async {
  final l = AppLocalizations.of(context);
  final open = {
    for (final ln in rowsOf(rfq['lines']))
      if (ln['awarded_quote_id'] == null) '${ln['id']}',
  };
  final notBest = rowsOf(quote['lines']).any((x) => open.contains('${x['rfq_line_id']}') && x['best'] != true);
  final reason = TextEditingController();
  String? error;
  return showDialog<String>(
    context: context,
    builder: (dc) => StatefulBuilder(
      builder: (dc, set) => AlertDialog(
        title: Text('${l.pc_awardTitle} · ${quote['party_name']}'),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Text(notBest ? l.pc_awardNeedsReason : l.pc_awardLowest),
            if (notBest)
              TextField(
                key: const Key('award-reason'),
                controller: reason,
                maxLength: 500,
                decoration: InputDecoration(labelText: l.pc_awardReason),
              ),
            if (error != null) Text(error!, style: TextStyle(color: Theme.of(dc).colorScheme.error)),
          ],
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(dc), child: Text(l.cancel)),
          FilledButton(
            key: const Key('award-ok'),
            onPressed: () async {
              if (notBest && reason.text.trim().length < 3) {
                set(() => error = l.pc_awardNeedsReason);
                return;
              }
              try {
                final po = await ref
                    .read(procurementRepositoryProvider)
                    .award('${rfq['id']}', '${quote['id']}', reason: reason.text.trim());
                if (dc.mounted) Navigator.pop(dc, po['id'] as String?);
              } catch (e) {
                if (dc.mounted) showStockError(dc, e);
              }
            },
            child: Text(l.pc_award),
          ),
        ],
      ),
    ),
  );
}
