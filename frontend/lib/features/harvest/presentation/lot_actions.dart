import 'dart:typed_data';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';
import 'package:printing/printing.dart';

import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/qr_view.dart';
import '../data/harvest_repository.dart';
import 'harvest_page.dart' show fmtQty;
import 'lot_label_pdf.dart';

num? _num(String s) => num.tryParse(s.trim().replaceAll(',', '.'));

void _snack(BuildContext context, Object e) =>
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));

/// The ⋮ menu of a lot: split off a part (new lot, optional regrade), move to another store,
/// mark spoiled or processed, merge with other lots, show the label. [onDone] reloads.
class LotActionsButton extends ConsumerWidget {
  const LotActionsButton({super.key, required this.lot, required this.onDone});
  final Map<String, dynamic> lot;
  final VoidCallback onDone;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final left = (lot['qty_left'] as num?) ?? 0;
    final open = left > 0 && const ['in_store', 'part_sold'].contains(lot['status']);
    return PopupMenuButton<String>(
      key: const Key('lot-actions'),
      tooltip: l.lotActions,
      onSelected: (a) async {
        final Future<bool> run;
        if (a == 'label') {
          run = _label(context);
        } else if (a == 'merge') {
          run = _merge(context, ref);
        } else {
          run = _move(context, ref, a);
        }
        if (await run) onDone();
      },
      itemBuilder: (_) => [
        if (open) PopupMenuItem(value: 'split', child: Text(l.splitLot)),
        if (open) PopupMenuItem(value: 'store', child: Text(l.moveToStore)),
        if (open) PopupMenuItem(value: 'spoil', child: Text(l.markSpoiled)),
        if (open) PopupMenuItem(value: 'process', child: Text(l.markProcessed)),
        if (open) PopupMenuItem(value: 'merge', child: Text(l.mergeLots)),
        PopupMenuItem(value: 'label', child: Text(l.lotLabel)),
      ],
    );
  }

  Future<bool> _move(BuildContext context, WidgetRef ref, String kind) async {
    final l = AppLocalizations.of(context);
    final repo = ref.read(harvestRepositoryProvider);
    final lang = Localizations.localeOf(context).languageCode;
    List<HarvestOption> stores = const [], grades = const [];
    try {
      if (kind == 'store') stores = await repo.stores();
      if (kind == 'split') grades = await repo.grades(lang);
    } catch (e) {
      if (context.mounted) _snack(context, e);
      return false;
    }
    if (!context.mounted) return false;
    final qty = TextEditingController();
    final notes = TextEditingController();
    String? store, grade;
    String? err;
    final title = switch (kind) {
      'split' => l.splitLot,
      'store' => l.moveToStore,
      'spoil' => l.markSpoiled,
      _ => l.markProcessed,
    };
    final ok = await showDialog<bool>(
      context: context,
      builder: (dc) => StatefulBuilder(
        builder: (dc, set) => AlertDialog(
          title: Text('$title · ${lot['code']}'),
          scrollable: true,
          content: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              if (kind != 'store')
                TextField(
                  key: const Key('lot-move-qty'),
                  controller: qty,
                  keyboardType: const TextInputType.numberWithOptions(decimal: true),
                  decoration: InputDecoration(
                    labelText: l.quantity,
                    suffixText: lot['unit'] as String?,
                    helperText: l.lotLeft(
                      fmtQty(lot['qty_left'] as num?),
                      fmtQty(lot['qty'] as num?),
                      '${lot['unit']}',
                    ),
                    errorText: err,
                  ),
                ),
              if (kind == 'store')
                DropdownButtonFormField<String>(
                  key: const Key('lot-move-store'),
                  initialValue: store,
                  isExpanded: true,
                  decoration: InputDecoration(labelText: l.toStore, errorText: err),
                  items: [
                    for (final s in stores)
                      DropdownMenuItem(
                        value: s.id,
                        child: Text(s.label, overflow: TextOverflow.ellipsis),
                      ),
                  ],
                  onChanged: (v) => set(() => store = v),
                ),
              if (kind == 'split' && grades.isNotEmpty)
                DropdownButtonFormField<String?>(
                  initialValue: grade,
                  isExpanded: true,
                  decoration: InputDecoration(labelText: l.newGrade),
                  items: [
                    DropdownMenuItem(value: null, child: Text(l.sameGrade)),
                    for (final g in grades)
                      DropdownMenuItem(
                        value: g.id,
                        child: Text(g.label, overflow: TextOverflow.ellipsis),
                      ),
                  ],
                  onChanged: (v) => set(() => grade = v),
                ),
              TextField(
                controller: notes,
                decoration: InputDecoration(labelText: l.notesNoNames),
              ),
            ],
          ),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
            FilledButton(
              key: const Key('lot-move-save'),
              onPressed: () {
                final q = _num(qty.text);
                if (kind == 'store' ? store == null : (q == null || q <= 0 || q > ((lot['qty_left'] as num?) ?? 0))) {
                  set(() => err = kind == 'store' ? l.required : l.enterQuantity);
                  return;
                }
                Navigator.of(dc).pop(true);
              },
              child: Text(l.save),
            ),
          ],
        ),
      ),
    );
    if (ok != true || !context.mounted) return false;
    try {
      await repo.sendJson('POST', '/v1/lots/${lot['id']}/moves', {
        'kind': kind,
        if (kind != 'store') 'qty': _num(qty.text),
        'store_id': ?store,
        'grade': ?grade,
        if (notes.text.trim().isNotEmpty) 'notes': notes.text.trim(),
      });
      return true;
    } catch (e) {
      if (context.mounted) _snack(context, e);
      return false;
    }
  }

  Future<bool> _merge(BuildContext context, WidgetRef ref) async {
    final l = AppLocalizations.of(context);
    final repo = ref.read(harvestRepositoryProvider);
    List<HarvestRow> lots;
    try {
      lots = (await repo.sellableLots())
          .where((r) => r.id != lot['id'] && r.unit == lot['unit'] && r.json['farm_id'] == lot['farm_id'])
          .toList();
    } catch (e) {
      if (context.mounted) _snack(context, e);
      return false;
    }
    if (!context.mounted) return false;
    final picked = <String>{};
    final ok = await showDialog<bool>(
      context: context,
      builder: (dc) => StatefulBuilder(
        builder: (dc, set) => AlertDialog(
          title: Text('${l.mergeLots} · ${lot['code']}'),
          scrollable: true,
          content: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(l.mergeHint),
              if (lots.isEmpty) Padding(padding: const EdgeInsets.only(top: 12), child: Text(l.noLotsToMerge)),
              for (final r in lots)
                CheckboxListTile(
                  key: Key('merge-${r.code}'),
                  contentPadding: EdgeInsets.zero,
                  value: picked.contains(r.id),
                  title: Text(r.code),
                  subtitle: Text(l.lotLeft(fmtQty(r.qtyLeft), fmtQty(r.qty), r.unit)),
                  onChanged: (v) => set(() => v == true ? picked.add(r.id) : picked.remove(r.id)),
                ),
            ],
          ),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
            FilledButton(
              key: const Key('merge-save'),
              onPressed: picked.isEmpty ? null : () => Navigator.of(dc).pop(true),
              child: Text(l.mergeLots),
            ),
          ],
        ),
      ),
    );
    if (ok != true || !context.mounted) return false;
    try {
      final res = await repo.sendJson('POST', '/v1/lots/merge', {
        'lot_ids': [lot['id'], ...picked],
      });
      if (context.mounted) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.mergedInto('${res['code'] ?? ''}'))));
      }
      return true;
    } catch (e) {
      if (context.mounted) _snack(context, e);
      return false;
    }
  }

  /// A label for the crate or bag: a QR code of the lot code (scan → search the lot), the code
  /// large, crop, grade, date and quantity.
  Future<bool> _label(BuildContext context) async {
    final l = AppLocalizations.of(context);
    final t = Theme.of(context).textTheme;
    await showDialog<void>(
      context: context,
      builder: (dc) => AlertDialog(
        title: Text(l.lotLabel),
        scrollable: true,
        content: Container(
          key: const Key('lot-label'),
          padding: const EdgeInsets.all(16),
          decoration: BoxDecoration(border: Border.all(color: Theme.of(context).colorScheme.outline, width: 2)),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              QrView(key: const Key('lot-qr'), data: '${lot['code']}'),
              FittedBox(child: Text('${lot['code']}', style: t.displaySmall)),
              if (lot['crop_name'] != null) Text('${lot['crop_name']}', style: t.titleMedium),
              Text(
                [
                  lot['date'],
                  if (lot['grade_code'] != null) '${lot['grade_code']}'.toUpperCase(),
                  '${fmtQty(lot['qty'] as num?)} ${lot['unit'] ?? ''}',
                ].join(' · '),
                textAlign: TextAlign.center,
              ),
            ],
          ),
        ),
        actions: [
          TextButton(onPressed: () => Navigator.of(dc).pop(), child: Text(l.close)),
          FilledButton.icon(
            key: const Key('lot-label-print'),
            icon: const Icon(Icons.print_outlined),
            label: Text(l.printLabel),
            onPressed: () => _printLabel(dc),
          ),
        ],
      ),
    );
    return false;
  }

  /// Prints the label (or saves/shares it as a PDF) through the system print dialog: 100 × 70 mm.
  Future<void> _printLabel(BuildContext context) async {
    final qty = '${fmtQty(lot['qty'] as num?)} ${lot['unit'] ?? ''}'.trim();
    try {
      await Printing.layoutPdf(
        name: 'lot-${lot['code']}',
        format: lotLabelFormat,
        onLayout: (_) async => Uint8List.fromList(await lotLabelPdf(lot, qtyText: qty)),
      );
    } catch (e) {
      if (context.mounted) _snack(context, e);
    }
  }
}
