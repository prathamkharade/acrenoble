import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/access/org_access.dart';
import '../../../core/pagination/paged.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart' show ContentWidth;
import '../data/stock_repository.dart';
import 'stock_forms.dart';

class _Line {
  _Line({this.item, String qty = '', String price = '', String tax = '0', this.unit = '', this.freight = 0})
    : qty = TextEditingController(text: qty),
      price = TextEditingController(text: price),
      tax = TextEditingController(text: tax);
  StockRow? item;
  String unit;
  final num freight; // a quote's freight share (M13-B3), kept as it was
  final TextEditingController qty, price, tax;

  num get total {
    final q = parseNum(qty.text) ?? 0, p = parseNum(price.text) ?? 0, t = parseNum(tax.text) ?? 0;
    return q * p * (1 + t / 100) + freight;
  }

  void dispose() {
    qty.dispose();
    price.dispose();
    tax.dispose();
  }
}

/// Stock → New purchase (or edit a draft/rejected one): supplier, invoice, lines (item, quantity
/// in any unit of the item's kind, price, tax), "machines or tools" (received → assets). Save as
/// draft or save and submit (approval rules apply).
class PurchaseFormPage extends ConsumerStatefulWidget {
  const PurchaseFormPage({super.key, this.purchaseId});
  final String? purchaseId;

  @override
  ConsumerState<PurchaseFormPage> createState() => _PurchaseFormPageState();
}

class _PurchaseFormPageState extends ConsumerState<PurchaseFormPage> {
  final _invoice = TextEditingController();
  final _notes = TextEditingController();
  List<StockRow> _items = const [];
  List<LookupOption> _suppliers = const [];
  String? _supplier;
  bool _asset = false, _busy = true, _saving = false;
  int _version = 0;
  String? _error;
  final _lines = <_Line>[];

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _invoice.dispose();
    _notes.dispose();
    for (final x in _lines) {
      x.dispose();
    }
    super.dispose();
  }

  Future<void> _load() async {
    final repo = ref.read(stockRepositoryProvider);
    try {
      final items = (await repo.list('/v1/items', const ListQuery(sort: 'name', limit: 100), null)).items;
      final sup = await repo.parties(kind: 'supplier');
      StockRow? p;
      if (widget.purchaseId != null) p = await repo.get('/v1/purchases/${widget.purchaseId}');
      if (!mounted) return;
      setState(() {
        _items = items;
        _suppliers = sup;
        if (p != null) {
          _supplier = p.json['party_id'] as String?;
          _invoice.text = p.json['invoice_no'] as String? ?? '';
          _notes.text = p.json['notes'] as String? ?? '';
          _asset = p.json['is_asset'] == true;
          _version = p.version;
          for (final x in ((p.json['lines'] as List?) ?? const []).cast<Map<String, dynamic>>()) {
            final it = items.where((i) => i.id == x['item_id']).firstOrNull;
            _lines.add(
              _Line(
                item: it,
                unit: it?.unit ?? (x['unit'] as String? ?? ''),
                qty: '${x['qty'] ?? ''}',
                price: x['price'] == null ? '' : '${x['price']}',
                tax: '${x['tax_pct'] ?? 0}',
                freight: (x['freight'] as num?) ?? 0,
              ),
            );
          }
        }
        if (_lines.isEmpty) _lines.add(_Line());
        _busy = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _busy = false);
      showStockError(context, e);
    }
  }

  Future<void> _addSupplier() async {
    final row = await showPartyForm(context, ref, kind: 'supplier');
    if (row == null || !mounted) return;
    setState(() {
      _suppliers = [..._suppliers, LookupOption(row.id, row.name)];
      _supplier = row.id;
    });
  }

  Future<void> _save({required bool submit}) async {
    final l = AppLocalizations.of(context);
    final lines = [
      for (final x in _lines)
        if (x.item != null)
          {
            'item_id': x.item!.id,
            'qty': parseNum(x.qty.text),
            if (x.unit != x.item!.unit) 'unit': x.unit,
            'price': ?parseNum(x.price.text),
            'tax_pct': parseNum(x.tax.text) ?? 0,
            if (x.freight > 0) 'freight': x.freight,
          },
    ];
    if (lines.isEmpty || lines.any((x) => (x['qty'] as num? ?? 0) <= 0)) {
      setState(() => _error = l.purchaseNeedsLines);
      return;
    }
    setState(() {
      _saving = true;
      _error = null;
    });
    try {
      await ref.read(stockRepositoryProvider).savePurchase(widget.purchaseId, {
        'party_id': _supplier,
        'invoice_no': _invoice.text.trim(),
        'notes': _notes.text.trim(),
        'is_asset': _asset,
        'lines': lines,
        if (submit) 'submit': true,
        if (widget.purchaseId != null) 'version': _version,
      });
      if (mounted) Navigator.of(context).pop(true);
    } catch (e) {
      if (mounted) showStockError(context, e);
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final seeMoney = ref.watch(seeMoneyProvider);
    final total = _lines.fold<num>(0, (s, x) => s + x.total);
    return Scaffold(
      appBar: AppBar(title: Text(widget.purchaseId == null ? l.newPurchase : l.editPurchase)),
      body: _busy
          ? const Center(child: CircularProgressIndicator())
          : ContentWidth(
              child: ListView(
                key: const Key('purchase-form'),
                padding: const EdgeInsets.fromLTRB(16, 8, 16, 96),
                children: [
                  Row(
                    children: [
                      Expanded(
                        child: DropdownButtonFormField<String?>(
                          key: const Key('purchase-supplier'),
                          initialValue: _supplier,
                          isExpanded: true,
                          decoration: InputDecoration(labelText: l.partyKind_supplier),
                          items: [
                            DropdownMenuItem(value: null, child: Text(l.none)),
                            for (final s in _suppliers)
                              DropdownMenuItem(
                                value: s.id,
                                child: Text(s.label, overflow: TextOverflow.ellipsis),
                              ),
                          ],
                          onChanged: (v) => setState(() => _supplier = v),
                        ),
                      ),
                      IconButton(tooltip: l.addParty, icon: const Icon(Icons.person_add_alt), onPressed: _addSupplier),
                    ],
                  ),
                  TextField(
                    controller: _invoice,
                    maxLength: 60,
                    decoration: InputDecoration(labelText: l.invoiceNo),
                  ),
                  SwitchListTile(
                    key: const Key('purchase-asset'),
                    contentPadding: EdgeInsets.zero,
                    value: _asset,
                    title: Text(l.assetPurchase),
                    subtitle: Text(l.assetPurchaseHint),
                    onChanged: (v) => setState(() => _asset = v),
                  ),
                  const Divider(),
                  for (final (i, x) in _lines.indexed) _lineCard(l, i, x, seeMoney),
                  Align(
                    alignment: AlignmentDirectional.centerStart,
                    child: TextButton.icon(
                      key: const Key('purchase-add-line'),
                      icon: const Icon(Icons.add),
                      label: Text(l.addLine),
                      onPressed: () => setState(() => _lines.add(_Line())),
                    ),
                  ),
                  if (seeMoney)
                    Padding(
                      padding: const EdgeInsets.symmetric(vertical: 12),
                      child: Row(
                        children: [
                          Expanded(child: Text(l.total)),
                          Flexible(
                            child: Text(
                              total.toStringAsFixed(2),
                              style: Theme.of(context).textTheme.titleMedium,
                              textAlign: TextAlign.end,
                            ),
                          ),
                        ],
                      ),
                    ),

                  TextField(
                    controller: _notes,
                    decoration: InputDecoration(labelText: l.notesNoNames),
                  ),
                  if (_error != null)
                    Padding(
                      padding: const EdgeInsets.only(top: 8),
                      child: Text(_error!, style: TextStyle(color: Theme.of(context).colorScheme.error)),
                    ),
                  const SizedBox(height: 16),
                  Wrap(
                    spacing: 8,
                    runSpacing: 8,
                    alignment: WrapAlignment.end,
                    children: [
                      OutlinedButton(
                        key: const Key('purchase-save-draft'),
                        onPressed: _saving ? null : () => _save(submit: false),
                        child: Text(l.saveDraft),
                      ),
                      FilledButton(
                        key: const Key('purchase-submit'),
                        onPressed: _saving ? null : () => _save(submit: true),
                        child: Text(l.saveAndSubmit),
                      ),
                    ],
                  ),
                ],
              ),
            ),
    );
  }

  Widget _lineCard(AppLocalizations l, int i, _Line x, bool seeMoney) {
    final units = x.item == null ? const <String>[] : entryUnits(x.item!.json);
    return Card(
      key: Key('purchase-line-$i'),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(12, 4, 4, 8),
        child: Column(
          children: [
            Row(
              children: [
                Expanded(
                  child: DropdownButtonFormField<String>(
                    key: Key('purchase-line-item-$i'),
                    initialValue: x.item?.id,
                    isExpanded: true,
                    decoration: InputDecoration(labelText: l.item),
                    items: [
                      for (final it in _items)
                        DropdownMenuItem(
                          value: it.id,
                          child: Text(it.name, overflow: TextOverflow.ellipsis),
                        ),
                    ],
                    onChanged: (v) => setState(() {
                      x.item = _items.firstWhere((it) => it.id == v);
                      x.unit = x.item!.unit;
                    }),
                  ),
                ),
                IconButton(
                  tooltip: l.remove,
                  icon: const Icon(Icons.delete_outline),
                  onPressed: _lines.length == 1
                      ? null
                      : () => setState(() {
                          _lines.removeAt(i).dispose();
                        }),
                ),
              ],
            ),
            Padding(
              padding: const EdgeInsets.only(right: 8),
              child: Wrap(
                spacing: 8,
                children: [
                  SizedBox(
                    width: 120,
                    child: TextField(
                      key: Key('purchase-line-qty-$i'),
                      controller: x.qty,
                      onChanged: (_) => setState(() {}),
                      keyboardType: const TextInputType.numberWithOptions(decimal: true),
                      decoration: InputDecoration(labelText: l.quantity),
                    ),
                  ),
                  if (units.isNotEmpty)
                    SizedBox(
                      width: 110,
                      child: DropdownButtonFormField<String>(
                        initialValue: units.contains(x.unit) ? x.unit : units.first,
                        isExpanded: true,
                        decoration: InputDecoration(labelText: l.unit),
                        items: [
                          for (final u in units)
                            DropdownMenuItem(
                              value: u,
                              child: Text(entryUnitLabel(l, x.item!.json, u), overflow: TextOverflow.ellipsis),
                            ),
                        ],
                        onChanged: (v) => setState(() => x.unit = v ?? x.unit),
                      ),
                    ),
                  if (seeMoney)
                    SizedBox(
                      width: 120,
                      child: TextField(
                        key: Key('purchase-line-price-$i'),
                        controller: x.price,
                        onChanged: (_) => setState(() {}),
                        keyboardType: const TextInputType.numberWithOptions(decimal: true),
                        decoration: InputDecoration(labelText: l.pricePerUnit),
                      ),
                    ),
                  if (seeMoney)
                    SizedBox(
                      width: 90,
                      child: TextField(
                        controller: x.tax,
                        onChanged: (_) => setState(() {}),
                        keyboardType: const TextInputType.numberWithOptions(decimal: true),
                        decoration: InputDecoration(labelText: l.taxPct),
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
