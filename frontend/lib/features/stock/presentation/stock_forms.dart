import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../data/stock_repository.dart';

/// Units a quantity can be typed in for an item kept in [unit] (same kind only; the server
/// converts to the item's unit and refuses other kinds).
List<String> unitFamily(String unit) => switch (unit) {
  'kg' || 'g' || 'quintal' || 't' => const ['kg', 'g', 'quintal', 't'],
  'l' || 'ml' || 'kl' => const ['l', 'ml', 'kl'],
  _ => [unit],
};

/// Units a quantity of [item] (an /v1/items row) can be typed in: its unit's family, "pack" when the item
/// has a pack ("bag of 50 kg"), and the other of weight/volume when it has a density (kg per litre).
/// The server converts each to the item's unit (stock.Convert).
List<String> entryUnits(Map<String, dynamic> item) {
  final unit = item['unit'] as String? ?? '';
  final fam = unitFamily(unit);
  final dense = item['density'] != null;
  return [
    ...fam,
    if (dense && fam.contains('kg')) ...unitFamily('l'),
    if (dense && fam.contains('l')) ...unitFamily('kg'),
    if (item['pack_qty'] != null) 'pack',
  ];
}

/// "bag (50 kg)" for the pack unit, else the unit code.
String entryUnitLabel(AppLocalizations l, Map<String, dynamic> item, String u) {
  if (u != 'pack') return u;
  final name = (item['pack_name'] as String? ?? '').trim();
  final q = item['pack_qty'] as num?;
  final qs = q == null ? '' : (q == q.roundToDouble() ? q.toInt().toString() : '$q');
  return '${name.isEmpty ? l.packLabel : name} ($qs ${item['unit'] ?? ''})';
}

/// Every unit an item can be kept in.
const itemUnits = ['kg', 'g', 'quintal', 't', 'l', 'ml', 'kl', 'pcs'];

num? parseNum(String s) => num.tryParse(s.trim().replaceAll(',', '.'));

String moveKindLabel(AppLocalizations l, String k) => switch (k) {
  'issue' => l.moveKind_issue,
  'return' => l.moveKind_return,
  'adjust' => l.moveKind_adjust,
  'damage' => l.moveKind_damage,
  'transfer' => l.moveKind_transfer,
  'purchase_in' => l.moveKind_purchase_in,
  'harvest_in' => l.moveKind_harvest_in,
  'sale_out' => l.moveKind_sale_out,
  _ => k,
};

String partyKindLabel(AppLocalizations l, String k) => switch (k) {
  'supplier' => l.partyKind_supplier,
  'buyer' => l.buyer,
  'service' => l.partyKind_service,
  'labour_contractor' => l.partyKind_labour_contractor,
  'lab' => l.partyKind_lab,
  'vet' => l.partyKind_vet,
  'transporter' => l.partyKind_transporter,
  'lender' => l.partyKind_lender,
  'insurer' => l.partyKind_insurer,
  'government' => l.partyKind_government,
  _ => k,
};

const partyKinds = [
  'supplier',
  'buyer',
  'service',
  'labour_contractor',
  'lab',
  'vet',
  'transporter',
  'lender',
  'insurer',
  'government',
];

void showStockError(BuildContext context, Object e) =>
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));

/// Move stock of one item: issue, return, adjust (signed), damage, transfer between stores or a
/// direct receipt. Works offline (Outbox). Returns true when saved or queued.
Future<bool> showStockMoveDialog(BuildContext context, WidgetRef ref, StockRow item, {String kind = 'issue'}) async {
  final l = AppLocalizations.of(context);
  final repo = ref.read(stockRepositoryProvider);
  final seeMoney = ref.read(seeMoneyProvider);
  List<LookupOption> stores = const [];
  try {
    stores = await repo.stores();
  } catch (_) {}
  if (!context.mounted) return false;
  final qty = TextEditingController();
  final cost = TextEditingController();
  final notes = TextEditingController();
  final units = entryUnits(item.json);
  var unit = item.unit;
  var k = kind;
  String? from = item.json['store_id'] as String?;
  if (!stores.any((s) => s.id == from)) from = null;
  String? to;
  String? error;
  final ok = await showDialog<bool>(
    context: context,
    builder: (dc) => StatefulBuilder(
      builder: (dc, set) {
        final transfer = k == 'transfer';
        DropdownButtonFormField<String?> storePicker(
          Key key,
          String label,
          String? value,
          void Function(String?) on, {
          bool allowNone = true,
        }) => DropdownButtonFormField<String?>(
          key: key,
          initialValue: value,
          isExpanded: true,
          decoration: InputDecoration(labelText: label),
          items: [
            if (allowNone) DropdownMenuItem(value: null, child: Text(l.noStore)),
            for (final s in stores)
              DropdownMenuItem(
                value: s.id,
                child: Text(s.label, overflow: TextOverflow.ellipsis),
              ),
          ],
          onChanged: (v) => set(() => on(v)),
        );
        return AlertDialog(
          title: Text('${l.moveStock}: ${item.name}', overflow: TextOverflow.ellipsis, maxLines: 2),
          scrollable: true,
          content: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              DropdownButtonFormField<String>(
                key: const Key('move-kind'),
                initialValue: k,
                isExpanded: true,
                decoration: InputDecoration(labelText: l.kind),
                items: [
                  for (final x in const ['issue', 'return', 'transfer', 'adjust', 'damage', 'purchase_in'])
                    DropdownMenuItem(
                      value: x,
                      child: Text(moveKindLabel(l, x), overflow: TextOverflow.ellipsis),
                    ),
                ],
                onChanged: (v) => set(() => k = v ?? k),
              ),
              Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Expanded(
                    flex: 3,
                    child: TextField(
                      key: const Key('move-qty'),
                      controller: qty,
                      keyboardType: const TextInputType.numberWithOptions(decimal: true, signed: true),
                      decoration: InputDecoration(
                        labelText: l.quantity,
                        helperText: k == 'adjust' ? l.adjustHint : null,
                        helperMaxLines: 2,
                        errorText: error,
                      ),
                    ),
                  ),
                  const SizedBox(width: 8),
                  Expanded(
                    flex: 2,
                    child: DropdownButtonFormField<String>(
                      key: const Key('move-unit'),
                      initialValue: unit,
                      isExpanded: true,
                      decoration: InputDecoration(labelText: l.unit),
                      items: [
                        for (final u in units)
                          DropdownMenuItem(
                            value: u,
                            child: Text(entryUnitLabel(l, item.json, u), overflow: TextOverflow.ellipsis),
                          ),
                      ],
                      onChanged: (v) => set(() => unit = v ?? unit),
                    ),
                  ),
                ],
              ),
              if (stores.isNotEmpty)
                storePicker(const Key('move-from'), transfer ? l.fromStore : l.store, from, (v) => from = v),
              if (transfer && stores.isNotEmpty)
                storePicker(const Key('move-to'), l.toStore, to, (v) => to = v, allowNone: false),
              if (seeMoney && (k == 'purchase_in' || k == 'adjust'))
                TextField(
                  key: const Key('move-cost'),
                  controller: cost,
                  keyboardType: const TextInputType.numberWithOptions(decimal: true),
                  decoration: InputDecoration(labelText: l.unitCost(item.unit)),
                ),
              TextField(
                controller: notes,
                maxLength: 2000,
                decoration: InputDecoration(labelText: l.notesNoNames),
              ),
            ],
          ),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
            FilledButton(
              key: const Key('move-save'),
              onPressed: () {
                final q = parseNum(qty.text);
                final bad = q == null || q == 0 || (k != 'adjust' && q < 0);
                final noTarget = transfer && (to == null || to == from);
                if (bad || noTarget) {
                  set(() => error = bad ? l.enterQuantity : l.chooseOtherStore);
                  return;
                }
                Navigator.of(dc).pop(true);
              },
              child: Text(l.save),
            ),
          ],
        );
      },
    ),
  );
  if (ok != true || !context.mounted) return false;
  final c = parseNum(cost.text);
  try {
    final row = await repo.move({
      'item_id': item.id,
      'kind': k,
      'qty': parseNum(qty.text),
      if (unit != item.unit) 'unit': unit,
      'store_id': ?from,
      if (k == 'transfer') 'to_store_id': to,
      'unit_cost': ?c,
      if (notes.text.trim().isNotEmpty) 'notes': notes.text.trim(),
    });
    if (row == null && context.mounted) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.savedOffline)));
    }
    return true;
  } catch (e) {
    if (context.mounted) showStockError(context, e);
    return false;
  }
}

/// Add or edit a party (supplier, buyer, transporter…). Returns the saved row.
Future<StockRow?> showPartyForm(
  BuildContext context,
  WidgetRef ref, {
  StockRow? party,
  String kind = 'supplier',
}) async {
  final l = AppLocalizations.of(context);
  final j = party?.json ?? const <String, dynamic>{};
  final name = TextEditingController(text: j['name'] as String? ?? '');
  final contact = TextEditingController(text: j['contact_name'] as String? ?? '');
  final phone = TextEditingController(text: j['phone'] as String? ?? '');
  final gstin = TextEditingController(text: j['gstin'] as String? ?? '');
  final credit = TextEditingController(text: (j['credit_days'] as num?)?.toString() ?? '');
  final notes = TextEditingController(text: j['notes'] as String? ?? '');
  var k = j['kind'] as String? ?? kind;
  String? nameErr;
  final ok = await showDialog<bool>(
    context: context,
    builder: (dc) => StatefulBuilder(
      builder: (dc, set) => AlertDialog(
        title: Text(party == null ? l.addParty : l.editParty),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            DropdownButtonFormField<String>(
              key: const Key('party-kind'),
              initialValue: k,
              isExpanded: true,
              decoration: InputDecoration(labelText: l.kind),
              items: [
                for (final x in partyKinds)
                  DropdownMenuItem(
                    value: x,
                    child: Text(partyKindLabel(l, x), overflow: TextOverflow.ellipsis),
                  ),
              ],
              onChanged: (v) => set(() => k = v ?? k),
            ),
            TextField(
              key: const Key('party-name'),
              controller: name,
              maxLength: 160,
              decoration: InputDecoration(labelText: l.name, errorText: nameErr),
            ),
            TextField(
              controller: contact,
              maxLength: 120,
              decoration: InputDecoration(labelText: l.contactName),
            ),
            TextField(
              controller: phone,
              keyboardType: TextInputType.phone,
              decoration: InputDecoration(labelText: l.phone),
            ),
            TextField(
              controller: gstin,
              maxLength: 15,
              textCapitalization: TextCapitalization.characters,
              decoration: InputDecoration(labelText: l.gstin),
            ),
            TextField(
              controller: credit,
              keyboardType: TextInputType.number,
              decoration: InputDecoration(labelText: l.creditDays),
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
            key: const Key('party-save'),
            onPressed: () {
              if (name.text.trim().isEmpty) {
                set(() => nameErr = l.required);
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
  if (ok != true || !context.mounted) return null;
  String? changed(String key, String v) => (j[key] ?? '') == v ? null : v;
  final body = <String, dynamic>{
    'kind': k,
    'name': name.text.trim(),
    'contact_name': ?changed('contact_name', contact.text.trim()),
    'gstin': ?changed('gstin', gstin.text.trim().toUpperCase()),
    'notes': ?changed('notes', notes.text.trim()),
    if (phone.text.trim() != (j['phone'] ?? '')) 'phone': phone.text.trim().isEmpty ? null : phone.text.trim(),
    if (credit.text.trim() != ((j['credit_days'] as num?)?.toString() ?? ''))
      'credit_days': int.tryParse(credit.text.trim()),
    if (party != null) 'version': party.version,
  };
  try {
    return await ref.read(stockRepositoryProvider).saveParty(party?.id, body);
  } catch (e) {
    if (context.mounted) showStockError(context, e);
    return null;
  }
}
