import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart' show ContentWidth;
import '../data/harvest_repository.dart';
import 'harvest_page.dart' show fmtQty;

num? _num(String s) => num.tryParse(s.trim().replaceAll(',', '.'));

class _Line {
  String? lot;
  final qty = TextEditingController();
  final price = TextEditingController();
  num get amount => (_num(qty.text) ?? 0) * (_num(price.text) ?? 0);
  void dispose() {
    qty.dispose();
    price.dispose();
  }
}

/// Harvest → New sale: buyer (or walk-in), one line per lot (quantity in the lot's unit, price
/// per unit), discount, invoice number and transport (transporter, vehicle, freight and who
/// pays it). Works offline: the sale is queued and checked against what is left when it syncs.
class SaleFormPage extends ConsumerStatefulWidget {
  const SaleFormPage({super.key});

  @override
  ConsumerState<SaleFormPage> createState() => _SaleFormPageState();
}

class _SaleFormPageState extends ConsumerState<SaleFormPage> {
  final _invoice = TextEditingController();
  final _discount = TextEditingController();
  final _vehicle = TextEditingController();
  final _freight = TextEditingController();
  final _notes = TextEditingController();
  List<HarvestRow> _lots = const [];
  List<HarvestOption> _buyers = const [], _transporters = const [];
  String? _buyer, _transporter;
  String _freightBy = 'buyer';
  bool _busy = true, _saving = false, _transport = false;
  String? _error;
  final _lines = [_Line()];

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    for (final c in [_invoice, _discount, _vehicle, _freight, _notes]) {
      c.dispose();
    }
    for (final x in _lines) {
      x.dispose();
    }
    super.dispose();
  }

  Future<void> _load() async {
    final repo = ref.read(harvestRepositoryProvider);
    try {
      _lots = await repo.sellableLots();
      if (_lots.isNotEmpty) _lines.first.lot = _lots.first.id;
      _buyers = await repo.buyers();
      _transporters = await repo.parties('transporter');
    } catch (e) {
      // Offline: lots come from the cache; buyers/transporters may be missing (walk-in still works).
      if (mounted && !ApiException.from(e).isOffline) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
      }
    }
    if (mounted) setState(() => _busy = false);
  }

  num get _subtotal => _lines.fold<num>(0, (s, x) => s + x.amount);

  Future<void> _save() async {
    final l = AppLocalizations.of(context);
    final lines = [
      for (final x in _lines)
        if (x.lot != null) {'lot_id': x.lot, 'qty': _num(x.qty.text), 'price': _num(x.price.text)},
    ];
    final bad =
        lines.isEmpty ||
        lines.any((x) => (x['qty'] as num? ?? 0) <= 0 || (x['price'] as num? ?? -1) < 0) ||
        lines.map((x) => x['lot_id']).toSet().length != lines.length;
    final discount = _num(_discount.text) ?? 0;
    if (bad || discount < 0 || discount > _subtotal) {
      setState(() => _error = bad ? l.saleNeedsLines : l.discountTooHigh);
      return;
    }
    for (final x in lines) {
      final lot = _lots.firstWhere((r) => r.id == x['lot_id']);
      if ((x['qty'] as num) > (lot.qtyLeft ?? 0) + 1e-9) {
        setState(() => _error = l.overLeft(lot.code));
        return;
      }
    }
    setState(() {
      _saving = true;
      _error = null;
    });
    try {
      final row = await ref.read(harvestRepositoryProvider).createSale({
        'party_id': ?_buyer,
        'lines': lines,
        if (discount > 0) 'discount': discount,
        if (_invoice.text.trim().isNotEmpty) 'invoice_no': _invoice.text.trim(),
        if (_notes.text.trim().isNotEmpty) 'notes': _notes.text.trim(),
        if (_transport) ...{
          'transporter_id': ?_transporter,
          if (_vehicle.text.trim().isNotEmpty) 'vehicle_no': _vehicle.text.trim().toUpperCase(),
          'freight': ?_num(_freight.text),
          'freight_by': _freightBy,
        },
      });
      if (!mounted) return;
      if (row == null) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.savedOffline)));
      Navigator.of(context).pop(true);
    } catch (e) {
      if (mounted) setState(() => _error = ApiException.from(e).message);
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final discount = _num(_discount.text) ?? 0;
    return Scaffold(
      appBar: AppBar(
        title: Text(l.newSale),
        actions: [
          TextButton(
            key: const Key('sale-save'),
            onPressed: _saving || _lots.isEmpty || _busy ? null : _save,
            child: Text(l.save),
          ),
        ],
      ),
      body: _busy
          ? const Center(child: CircularProgressIndicator())
          : ContentWidth(
              child: ListView(
                key: const Key('sale-form'),
                padding: const EdgeInsets.fromLTRB(16, 8, 16, 96),
                children: [
                  DropdownButtonFormField<String?>(
                    key: const Key('sale-buyer'),
                    initialValue: _buyer,
                    isExpanded: true,
                    decoration: InputDecoration(labelText: l.buyer),
                    items: [
                      DropdownMenuItem(value: null, child: Text(l.walkIn)),
                      for (final b in _buyers)
                        DropdownMenuItem(
                          value: b.id,
                          child: Text(b.label, overflow: TextOverflow.ellipsis),
                        ),
                    ],
                    onChanged: (v) => setState(() => _buyer = v),
                  ),
                  if (_lots.isEmpty) Padding(padding: const EdgeInsets.symmetric(vertical: 16), child: Text(l.noLots)),
                  for (final (i, x) in _lines.indexed) _lineCard(l, i, x),
                  Align(
                    alignment: AlignmentDirectional.centerStart,
                    child: TextButton.icon(
                      key: const Key('sale-add-line'),
                      icon: const Icon(Icons.add),
                      label: Text(l.addLine),
                      onPressed: _lines.length >= _lots.length ? null : () => setState(() => _lines.add(_Line())),
                    ),
                  ),
                  TextField(
                    key: const Key('sale-discount'),
                    controller: _discount,
                    onChanged: (_) => setState(() {}),
                    keyboardType: const TextInputType.numberWithOptions(decimal: true),
                    decoration: InputDecoration(labelText: l.discount, helperText: l.discountHint, helperMaxLines: 2),
                  ),
                  ListTile(
                    contentPadding: EdgeInsets.zero,
                    title: Text(l.total),
                    subtitle: Text(l.subtotalLine(_subtotal.toStringAsFixed(2))),
                    trailing: Text(
                      (_subtotal - discount).toStringAsFixed(2),
                      style: Theme.of(context).textTheme.titleMedium,
                    ),
                  ),
                  TextField(
                    controller: _invoice,
                    maxLength: 60,
                    decoration: InputDecoration(labelText: l.invoiceNo),
                  ),
                  SwitchListTile(
                    key: const Key('sale-transport'),
                    contentPadding: EdgeInsets.zero,
                    value: _transport,
                    title: Text(l.transport),
                    onChanged: (v) => setState(() => _transport = v),
                  ),
                  if (_transport) ...[
                    DropdownButtonFormField<String?>(
                      initialValue: _transporter,
                      isExpanded: true,
                      decoration: InputDecoration(labelText: l.partyKind_transporter),
                      items: [
                        DropdownMenuItem(value: null, child: Text(l.none)),
                        for (final t in _transporters)
                          DropdownMenuItem(
                            value: t.id,
                            child: Text(t.label, overflow: TextOverflow.ellipsis),
                          ),
                      ],
                      onChanged: (v) => setState(() => _transporter = v),
                    ),
                    TextField(
                      key: const Key('sale-vehicle'),
                      controller: _vehicle,
                      maxLength: 20,
                      textCapitalization: TextCapitalization.characters,
                      decoration: InputDecoration(labelText: l.vehicleNo),
                    ),
                    TextField(
                      controller: _freight,
                      keyboardType: const TextInputType.numberWithOptions(decimal: true),
                      decoration: InputDecoration(labelText: l.freight),
                    ),
                    DropdownButtonFormField<String>(
                      initialValue: _freightBy,
                      isExpanded: true,
                      decoration: InputDecoration(labelText: l.freightPaidBy),
                      items: [
                        DropdownMenuItem(value: 'buyer', child: Text(l.buyer)),
                        DropdownMenuItem(value: 'farm', child: Text(l.farm)),
                      ],
                      onChanged: (v) => setState(() => _freightBy = v ?? _freightBy),
                    ),
                  ],
                  TextField(
                    controller: _notes,
                    decoration: InputDecoration(labelText: l.notesNoNames),
                  ),
                  if (_error != null)
                    Padding(
                      padding: const EdgeInsets.only(top: 8),
                      child: Text(_error!, style: TextStyle(color: Theme.of(context).colorScheme.error)),
                    ),
                ],
              ),
            ),
    );
  }

  Widget _lineCard(AppLocalizations l, int i, _Line x) {
    final lot = _lots.where((r) => r.id == x.lot).firstOrNull;
    return Card(
      key: Key('sale-line-$i'),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(12, 4, 4, 8),
        child: Column(
          children: [
            Row(
              children: [
                Expanded(
                  child: DropdownButtonFormField<String>(
                    key: Key(i == 0 ? 'sale-lot' : 'sale-lot-$i'),
                    initialValue: x.lot,
                    isExpanded: true,
                    decoration: InputDecoration(labelText: l.lot),
                    items: [
                      for (final r in _lots)
                        DropdownMenuItem(
                          value: r.id,
                          child: Text(
                            '${r.code} · ${l.lotLeft(fmtQty(r.qtyLeft), fmtQty(r.qty), r.unit)}',
                            overflow: TextOverflow.ellipsis,
                          ),
                        ),
                    ],
                    onChanged: (v) => setState(() => x.lot = v),
                  ),
                ),
                IconButton(
                  tooltip: l.remove,
                  icon: const Icon(Icons.delete_outline),
                  onPressed: _lines.length == 1 ? null : () => setState(() => _lines.removeAt(i).dispose()),
                ),
              ],
            ),
            Padding(
              padding: const EdgeInsets.only(right: 8),
              child: Row(
                children: [
                  Expanded(
                    child: TextField(
                      key: Key(i == 0 ? 'sale-qty' : 'sale-qty-$i'),
                      controller: x.qty,
                      onChanged: (_) => setState(() {}),
                      keyboardType: const TextInputType.numberWithOptions(decimal: true),
                      decoration: InputDecoration(labelText: l.quantity, suffixText: lot?.unit),
                    ),
                  ),
                  const SizedBox(width: 8),
                  Expanded(
                    child: TextField(
                      key: Key(i == 0 ? 'sale-price' : 'sale-price-$i'),
                      controller: x.price,
                      onChanged: (_) => setState(() {}),
                      keyboardType: const TextInputType.numberWithOptions(decimal: true),
                      decoration: InputDecoration(labelText: l.pricePerUnit),
                    ),
                  ),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}
