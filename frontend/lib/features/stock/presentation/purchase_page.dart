import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';
import 'package:printing/printing.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_client.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../ledger/presentation/books_widgets.dart';
import '../application/stock_controllers.dart';
import '../data/procurement_repository.dart';
import 'po_pdf.dart';
import 'stock_forms.dart';
import 'stock_page.dart' show purchaseStatusLabel;

String fmtQ(Object? v) {
  final n = (v as num?) ?? 0;
  return n == n.roundToDouble() ? n.toInt().toString() : n.toStringAsFixed(2);
}

/// One purchase / purchase order (M13-B3): supplier, PO number, ordered and expected dates, each line with what
/// was accepted and rejected so far, the goods receipts with their supplier review, and the actions: place the
/// order, record goods received (partial; offline-capable), close the order short, print the PO.
class PurchasePage extends ConsumerWidget {
  const PurchasePage({super.key, required this.purchaseId});
  final String purchaseId;

  String get _path => '/v1/purchases/$purchaseId';

  Future<void> _reload(WidgetRef ref) async {
    ref.invalidate(procurementRowProvider(_path));
    ref.invalidate(stockListProvider('/v1/purchases'));
    ref.invalidate(stockListProvider('/v1/items'));
  }

  Future<void> _act(BuildContext context, WidgetRef ref, Future<Object?> Function() f) async {
    try {
      await f();
    } catch (e) {
      if (context.mounted) showStockError(context, e);
    }
    await _reload(ref);
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final data = ref.watch(procurementRowProvider(_path));
    final seeMoney = ref.watch(seeMoneyProvider);
    final canEdit = ref.watch(canProvider('purchases.edit'));
    final canReceive = canEdit || ref.watch(canProvider('stock.create'));
    final po = data.value;
    final repo = ref.read(procurementRepositoryProvider);
    return Scaffold(
      appBar: AppBar(
        title: Text(po == null ? l.pc_purchase : '${po['po_no'] ?? po['party_name'] ?? l.pc_purchase}'),
        actions: [
          if (po != null && po['po_no'] != null)
            IconButton(
              key: const Key('po-print'),
              tooltip: l.pc_printPO,
              icon: const Icon(Icons.print_outlined),
              onPressed: () => _print(context, ref, po),
            ),
        ],
      ),
      body: data.when(
        loading: () => const Center(child: CircularProgressIndicator()),
        error: (e, _) => EmptyState(icon: Icons.cloud_off, title: '$e'),
        data: (j) {
          final status = '${j['status']}';
          final lines = rowsOf(j['lines']);
          final receipts = rowsOf(j['receipts']);
          final open = status == 'approved' || status == 'ordered';
          final rfq = j['rfq'] as Map<String, dynamic>?;
          return ContentWidth(
            child: RefreshIndicator(
              onRefresh: () => _reload(ref),
              child: ListView(
                key: const Key('po-page'),
                padding: const EdgeInsets.only(bottom: 96),
                children: [
                  if (j['_offline'] == true) ListTile(leading: const Icon(Icons.cloud_off), title: Text(l.pc_offline)),
                  ListTile(
                    title: Text('${j['party_name'] ?? '—'}'),
                    subtitle: Text(
                      [
                        purchaseStatusLabel(l, status),
                        if (j['ordered_on'] != null) '${l.pc_orderedOn}: ${j['ordered_on']}',
                        if (j['expected_on'] != null) '${l.pc_expectedOn}: ${j['expected_on']}',
                        if (rfq != null) l.pc_fromRFQ('${rfq['no']}'),
                      ].join(' · '),
                    ),
                  ),
                  for (final x in lines)
                    ListTile(
                      key: Key('po-line-${x['id']}'),
                      title: Text('${x['item_name']}'),
                      subtitle: Text(
                        [
                          l.pc_receivedQty(
                            fmtQ(((x['received'] as num?) ?? 0) - ((x['rejected'] as num?) ?? 0)),
                            fmtQ(x['qty']),
                            '${x['unit'] ?? ''}',
                          ),
                          if (((x['rejected'] as num?) ?? 0) > 0) '${l.pc_rejected}: ${fmtQ(x['rejected'])}',
                        ].join(' · '),
                      ),
                    ),
                  if (seeMoney && j['total'] != null)
                    AmountRow(key: const Key('po-total'), label: l.total, amount: j['total'] as num, strong: true),
                  if (open && (canEdit || canReceive))
                    Padding(
                      padding: const EdgeInsets.all(Tokens.md),
                      child: Wrap(
                        spacing: Tokens.sm,
                        runSpacing: Tokens.sm,
                        children: [
                          if (status == 'approved' && canEdit)
                            FilledButton.icon(
                              key: const Key('po-order'),
                              style: FilledButton.styleFrom(minimumSize: const Size(0, Tokens.touch)),
                              icon: const Icon(Icons.send_outlined),
                              label: Text(l.pc_order),
                              onPressed: () async {
                                final d = await _pickDate(context, l.pc_expectedOn);
                                if (context.mounted) {
                                  await _act(context, ref, () => repo.order(purchaseId, expectedOn: d));
                                }
                              },
                            ),
                          if (canReceive && j['is_asset'] != true)
                            FilledButton.tonalIcon(
                              key: const Key('po-receive'),
                              style: FilledButton.styleFrom(minimumSize: const Size(0, Tokens.touch)),
                              icon: const Icon(Icons.inventory_outlined),
                              label: Text(l.pc_addReceipt),
                              onPressed: () async {
                                if (await showReceiptDialog(context, ref, j) && context.mounted) await _reload(ref);
                              },
                            ),
                          if (canEdit && receipts.isNotEmpty)
                            OutlinedButton.icon(
                              key: const Key('po-close'),
                              style: OutlinedButton.styleFrom(minimumSize: const Size(0, Tokens.touch)),
                              icon: const Icon(Icons.done_all),
                              label: Text(l.pc_closeOrder),
                              onPressed: () async {
                                final ok = await showDialog<bool>(
                                  context: context,
                                  builder: (c) => AlertDialog(
                                    content: Text(l.pc_closeQ),
                                    actions: [
                                      TextButton(onPressed: () => Navigator.pop(c, false), child: Text(l.cancel)),
                                      FilledButton(
                                        key: const Key('po-close-ok'),
                                        onPressed: () => Navigator.pop(c, true),
                                        child: Text(l.pc_closeOrder),
                                      ),
                                    ],
                                  ),
                                );
                                if (ok == true && context.mounted) {
                                  await _act(context, ref, () => repo.close(purchaseId));
                                }
                              },
                            ),
                        ],
                      ),
                    ),
                  if (receipts.isNotEmpty) ReportHeading(l.pc_receipts),
                  for (final r in receipts) _ReceiptCard(receipt: r, canEdit: canEdit, onChanged: () => _reload(ref)),
                ],
              ),
            ),
          );
        },
      ),
    );
  }

  Future<String?> _pickDate(BuildContext context, String help) async {
    final now = DateTime.now();
    final d = await showDatePicker(
      context: context,
      helpText: help,
      initialDate: now,
      firstDate: DateTime(now.year - 1),
      lastDate: DateTime(now.year + 2),
    );
    return d == null ? null : ymd(d);
  }

  Future<void> _print(BuildContext context, WidgetRef ref, Map<String, dynamic> po) async {
    final l = AppLocalizations.of(context);
    var farm = '';
    try {
      final r = await ref.read(dioProvider).get<Map<String, dynamic>>('/v1/org');
      farm = '${r.data?['name'] ?? ''}';
    } catch (_) {}
    final labels = PoLabels(
      title: l.pc_poTitle,
      poNo: l.pc_poNo,
      date: l.pc_poDate,
      to: l.pc_poTo,
      deliverBy: l.pc_expectedOn,
      item: l.pc_poItem,
      qty: l.pc_poQty,
      rate: l.pc_poRate,
      tax: l.pc_poTax,
      freight: l.pc_freight,
      amount: l.pc_poAmount,
      total: l.pc_poTotal,
      terms: l.pc_terms,
    );
    try {
      await Printing.layoutPdf(
        name: 'po-${po['po_no']}',
        onLayout: (_) async => Uint8List.fromList(await purchaseOrderPdf(po, farmName: farm, l: labels)),
      );
    } catch (e) {
      if (context.mounted) showStockError(context, e);
    }
  }
}

class _ReceiptCard extends ConsumerWidget {
  const _ReceiptCard({required this.receipt, required this.canEdit, required this.onChanged});
  final Map<String, dynamic> receipt;
  final bool canEdit;
  final VoidCallback onChanged;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final rv = receipt['review'] as Map<String, dynamic>?;
    String score(Object? v) => v == null ? l.pc_notRated : '$v/5';
    return Card(
      key: Key('receipt-${receipt['no']}'),
      margin: const EdgeInsets.symmetric(horizontal: Tokens.md, vertical: Tokens.xs),
      child: Padding(
        padding: const EdgeInsets.all(Tokens.md),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text('${receipt['no']} · ${receipt['date']}', style: Theme.of(context).textTheme.titleSmall),
            for (final x in rowsOf(receipt['lines']))
              Text(
                [
                  '${x['item_name']}: ${l.pc_received} ${fmtQ(x['qty_received'])} ${x['unit'] ?? ''}',
                  if (((x['qty_rejected'] as num?) ?? 0) > 0) '${l.pc_rejected} ${fmtQ(x['qty_rejected'])}',
                  if ('${x['reason'] ?? ''}'.isNotEmpty) '${x['reason']}',
                ].join(' · '),
              ),
            if ('${receipt['notes'] ?? ''}'.isNotEmpty) Text('${receipt['notes']}'),
            if (rv != null) ...[
              const SizedBox(height: Tokens.sm),
              Wrap(
                spacing: Tokens.sm,
                runSpacing: Tokens.xs,
                crossAxisAlignment: WrapCrossAlignment.center,
                children: [
                  Chip(
                    avatar: const Icon(Icons.schedule, size: 18),
                    label: Text('${l.pc_onTime} ${score(rv['on_time'])}'),
                  ),
                  Chip(
                    avatar: const Icon(Icons.verified_outlined, size: 18),
                    label: Text('${l.pc_quality} ${score(rv['quality'])}'),
                  ),
                  Chip(
                    avatar: const Icon(Icons.sell_outlined, size: 18),
                    label: Text('${l.pc_priceScore} ${score(rv['price'])}'),
                  ),
                  if (canEdit)
                    TextButton.icon(
                      key: Key('review-edit-${receipt['no']}'),
                      icon: const Icon(Icons.edit_outlined),
                      label: Text(l.pc_editReview),
                      onPressed: () async {
                        if (await showReviewDialog(context, ref, rv)) onChanged();
                      },
                    ),
                ],
              ),
              Text(
                [
                  if (rv['days_late'] != null && (rv['days_late'] as num) > 0) l.pc_daysLate('${rv['days_late']}'),
                  if (((rv['reject_pct'] as num?) ?? 0) > 0) l.pc_rejectPct('${rv['reject_pct']}'),
                  if (rv['edited'] == true) l.pc_edited,
                  if ('${rv['note'] ?? ''}'.isNotEmpty) '${rv['note']}',
                ].join(' · '),
                style: Theme.of(context).textTheme.bodySmall,
              ),
            ],
          ],
        ),
      ),
    );
  }
}

final _num = FilteringTextInputFormatter.allow(RegExp(r'[0-9.,]'));

/// Goods received against a purchase: per line, the quantity that arrived and how much of it was rejected
/// (with a reason). Goes through the Outbox (works offline). True when saved or queued.
Future<bool> showReceiptDialog(BuildContext context, WidgetRef ref, Map<String, dynamic> po) async {
  final l = AppLocalizations.of(context);
  final lines = rowsOf(po['lines']);
  final recv = [for (final _ in lines) TextEditingController()];
  final rej = [for (final _ in lines) TextEditingController()];
  final reason = [for (final _ in lines) TextEditingController()];
  final notes = TextEditingController();
  String? error;
  var date = ymd(DateTime.now());
  final saved = await showDialog<bool>(
    context: context,
    builder: (dc) => StatefulBuilder(
      builder: (dc, set) => AlertDialog(
        title: Text(l.pc_addReceipt),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Align(
              alignment: AlignmentDirectional.centerStart,
              child: DateButton(label: l.date, value: date, onPicked: (d) => set(() => date = d)),
            ),
            for (final (i, x) in lines.indexed) ...[
              const SizedBox(height: Tokens.sm),
              Text(
                '${x['item_name']} · ${l.pc_receivedQty(fmtQ(((x['received'] as num?) ?? 0) - ((x['rejected'] as num?) ?? 0)), fmtQ(x['qty']), '${x['unit'] ?? ''}')}',
                style: Theme.of(dc).textTheme.bodyMedium,
              ),
              Wrap(
                spacing: Tokens.sm,
                children: [
                  SizedBox(
                    width: 110,
                    child: TextField(
                      key: Key('grn-recv-$i'),
                      controller: recv[i],
                      inputFormatters: [_num],
                      keyboardType: const TextInputType.numberWithOptions(decimal: true),
                      decoration: InputDecoration(labelText: l.pc_received),
                    ),
                  ),
                  SizedBox(
                    width: 110,
                    child: TextField(
                      key: Key('grn-rej-$i'),
                      controller: rej[i],
                      inputFormatters: [_num],
                      keyboardType: const TextInputType.numberWithOptions(decimal: true),
                      decoration: InputDecoration(labelText: l.pc_rejected),
                    ),
                  ),
                ],
              ),
              TextField(
                controller: reason[i],
                maxLength: 200,
                decoration: InputDecoration(labelText: l.pc_reason),
              ),
            ],
            TextField(
              controller: notes,
              decoration: InputDecoration(labelText: l.notesNoNames),
            ),
            if (error != null) Text(error!, style: TextStyle(color: Theme.of(dc).colorScheme.error)),
          ],
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(dc, false), child: Text(l.cancel)),
          FilledButton(
            key: const Key('grn-save'),
            onPressed: () async {
              final body = <Map<String, dynamic>>[
                for (final (i, x) in lines.indexed)
                  if ((parseNum(recv[i].text) ?? 0) > 0)
                    {
                      'purchase_line_id': x['id'],
                      'qty_received': parseNum(recv[i].text),
                      'qty_rejected': parseNum(rej[i].text) ?? 0,
                      if (reason[i].text.trim().isNotEmpty) 'reason': reason[i].text.trim(),
                    },
              ];
              if (body.isEmpty) {
                set(() => error = l.pc_receiptNothing);
                return;
              }
              try {
                final res = await ref.read(procurementRepositoryProvider).receipt('${po['id']}', {
                  'date': date,
                  'lines': body,
                  if (notes.text.trim().isNotEmpty) 'notes': notes.text.trim(),
                });
                if (res == null && dc.mounted) {
                  ScaffoldMessenger.of(dc).showSnackBar(SnackBar(content: Text(l.pc_receiptQueued)));
                }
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
  return saved == true;
}

/// Correct the automatic supplier review of one receipt: each score 1–5 or not rated, and a note.
Future<bool> showReviewDialog(BuildContext context, WidgetRef ref, Map<String, dynamic> rv) async {
  final l = AppLocalizations.of(context);
  final scores = <String, int?>{
    'on_time': (rv['on_time'] as num?)?.toInt(),
    'quality': (rv['quality'] as num?)?.toInt(),
    'price': (rv['price'] as num?)?.toInt(),
  };
  final note = TextEditingController(text: '${rv['note'] ?? ''}');
  final labels = {'on_time': l.pc_onTime, 'quality': l.pc_quality, 'price': l.pc_priceScore};
  final ok = await showDialog<bool>(
    context: context,
    builder: (dc) => StatefulBuilder(
      builder: (dc, set) => AlertDialog(
        title: Text(l.pc_editReview),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            for (final k in scores.keys)
              DropdownButtonFormField<int?>(
                key: Key('review-$k'),
                initialValue: scores[k],
                isExpanded: true,
                decoration: InputDecoration(labelText: labels[k]),
                items: [
                  DropdownMenuItem(value: null, child: Text(l.pc_notRated)),
                  for (var s = 1; s <= 5; s++) DropdownMenuItem(value: s, child: Text('$s/5')),
                ],
                onChanged: (v) => set(() => scores[k] = v),
              ),
            TextField(
              key: const Key('review-note'),
              controller: note,
              maxLength: 500,
              decoration: InputDecoration(labelText: l.notesNoNames),
            ),
          ],
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(dc, false), child: Text(l.cancel)),
          FilledButton(
            key: const Key('review-save'),
            onPressed: () async {
              try {
                await ref.read(procurementRepositoryProvider).updateReview('${rv['id']}', {
                  ...scores,
                  'note': note.text.trim(),
                  'version': rv['version'],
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
