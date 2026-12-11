import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/pagination/paged.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart' show ContentWidth;
import '../../ledger/presentation/books_widgets.dart';
import '../data/procurement_repository.dart';
import '../data/stock_repository.dart';
import 'stock_forms.dart';

String requestStatusLabel(AppLocalizations l, String s) => switch (s) {
  'open' => l.pc_reqStatus_open,
  'rfq' => l.pc_reqStatus_rfq,
  'ordered' => l.pc_reqStatus_ordered,
  'cancelled' => l.pc_reqStatus_cancelled,
  _ => s,
};

String rfqStatusLabel(AppLocalizations l, String s) => switch (s) {
  'open' => l.pc_rfqStatus_open,
  'awarded' => l.pc_rfqStatus_awarded,
  'cancelled' => l.pc_rfqStatus_cancelled,
  _ => s,
};

/// One editable item line: item, quantity in any unit of the item's kind, note.
class ItemLine {
  ItemLine({this.item, String qty = '', String note = '', this.unit = ''})
    : qty = TextEditingController(text: qty),
      note = TextEditingController(text: note);
  StockRow? item;
  String unit;
  final TextEditingController qty, note;

  Map<String, dynamic>? toJson() {
    final q = parseNum(qty.text);
    if (item == null || q == null || q <= 0) return null;
    return {
      'item_id': item!.id,
      'qty': q,
      if (unit.isNotEmpty && unit != item!.unit) 'unit': unit,
      if (note.text.trim().isNotEmpty) 'note': note.text.trim(),
    };
  }

  void dispose() {
    qty.dispose();
    note.dispose();
  }
}

/// The lines of a request or RFQ: item, quantity + unit, optional note; add / remove lines.
class ItemLinesEditor extends StatelessWidget {
  const ItemLinesEditor({
    super.key,
    required this.lines,
    required this.items,
    required this.onChanged,
    this.notes = true,
  });
  final List<ItemLine> lines;
  final List<StockRow> items;
  final VoidCallback onChanged;
  final bool notes;

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        for (final (i, x) in lines.indexed)
          Card(
            key: Key('pc-line-$i'),
            child: Padding(
              padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.xs, Tokens.xs, Tokens.sm),
              child: Column(
                children: [
                  Row(
                    children: [
                      Expanded(
                        child: DropdownButtonFormField<String>(
                          key: Key('pc-line-item-$i'),
                          initialValue: x.item?.id,
                          isExpanded: true,
                          decoration: InputDecoration(labelText: l.item),
                          items: [
                            for (final it in items)
                              DropdownMenuItem(
                                value: it.id,
                                child: Text(it.name, overflow: TextOverflow.ellipsis),
                              ),
                          ],
                          onChanged: (v) {
                            x.item = items.firstWhere((it) => it.id == v);
                            x.unit = x.item!.unit;
                            onChanged();
                          },
                        ),
                      ),
                      IconButton(
                        tooltip: l.remove,
                        icon: const Icon(Icons.delete_outline),
                        onPressed: lines.length == 1
                            ? null
                            : () {
                                lines.removeAt(i).dispose();
                                onChanged();
                              },
                      ),
                    ],
                  ),
                  Padding(
                    padding: const EdgeInsetsDirectional.only(end: Tokens.sm),
                    child: Wrap(
                      spacing: Tokens.sm,
                      children: [
                        SizedBox(
                          width: 120,
                          child: TextField(
                            key: Key('pc-line-qty-$i'),
                            controller: x.qty,
                            keyboardType: const TextInputType.numberWithOptions(decimal: true),
                            decoration: InputDecoration(labelText: l.quantity),
                          ),
                        ),
                        if (x.item != null && entryUnits(x.item!.json).isNotEmpty)
                          SizedBox(
                            width: 110,
                            child: DropdownButtonFormField<String>(
                              initialValue: entryUnits(x.item!.json).contains(x.unit)
                                  ? x.unit
                                  : entryUnits(x.item!.json).first,
                              isExpanded: true,
                              decoration: InputDecoration(labelText: l.unit),
                              items: [
                                for (final u in entryUnits(x.item!.json))
                                  DropdownMenuItem(
                                    value: u,
                                    child: Text(entryUnitLabel(l, x.item!.json, u), overflow: TextOverflow.ellipsis),
                                  ),
                              ],
                              onChanged: (v) {
                                x.unit = v ?? x.unit;
                                onChanged();
                              },
                            ),
                          ),
                      ],
                    ),
                  ),
                  if (notes)
                    Padding(
                      padding: const EdgeInsetsDirectional.only(end: Tokens.sm),
                      child: TextField(
                        controller: x.note,
                        maxLength: 200,
                        decoration: InputDecoration(labelText: l.pc_lineNote),
                      ),
                    ),
                ],
              ),
            ),
          ),
        Align(
          alignment: AlignmentDirectional.centerStart,
          child: TextButton.icon(
            key: const Key('pc-add-line'),
            icon: const Icon(Icons.add),
            label: Text(l.addLine),
            onPressed: () {
              lines.add(ItemLine());
              onChanged();
            },
          ),
        ),
      ],
    );
  }
}

Future<List<StockRow>> _items(WidgetRef ref) async =>
    (await ref.read(stockRepositoryProvider).list('/v1/items', const ListQuery(sort: 'name', limit: 100), null)).items;

List<ItemLine> _linesFrom(List<Map<String, dynamic>> rows, List<StockRow> items) => [
  for (final x in rows)
    () {
      final it = items.where((i) => i.id == x['item_id']).firstOrNull;
      final q = (x['qty'] as num?) ?? 0;
      return ItemLine(
        item: it,
        unit: it?.unit ?? '',
        qty: q == q.roundToDouble() ? '${q.toInt()}' : '$q',
        note: '${x['note'] ?? ''}',
      );
    }(),
];

/// Stock → Requests → New / edit a purchase request: what is needed, how much, by when.
class RequestFormPage extends ConsumerStatefulWidget {
  const RequestFormPage({super.key, this.requestId});
  final String? requestId;

  @override
  ConsumerState<RequestFormPage> createState() => _RequestFormPageState();
}

class _RequestFormPageState extends ConsumerState<RequestFormPage> {
  final _notes = TextEditingController();
  List<StockRow> _itemRows = const [];
  final _lines = <ItemLine>[];
  String? _needBy, _error;
  int _version = 0;
  bool _busy = true, _saving = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _notes.dispose();
    for (final x in _lines) {
      x.dispose();
    }
    super.dispose();
  }

  Future<void> _load() async {
    try {
      final items = await _items(ref);
      Map<String, dynamic>? r;
      if (widget.requestId != null) {
        r = await ref.read(procurementRepositoryProvider).get('/v1/purchase-requests/${widget.requestId}');
      }
      if (!mounted) return;
      setState(() {
        _itemRows = items;
        if (r != null) {
          _needBy = r['need_by'] as String?;
          _notes.text = '${r['notes'] ?? ''}';
          _version = (r['version'] as num?)?.toInt() ?? 1;
          _lines.addAll(_linesFrom(rowsOf(r['lines']), items));
        }
        if (_lines.isEmpty) _lines.add(ItemLine());
        _busy = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _busy = false);
      showStockError(context, e);
    }
  }

  Future<void> _save() async {
    final l = AppLocalizations.of(context);
    final lines = [for (final x in _lines) ?x.toJson()];
    if (lines.isEmpty || lines.length != _lines.where((x) => x.item != null).length) {
      setState(() => _error = l.pc_needsLines);
      return;
    }
    setState(() {
      _saving = true;
      _error = null;
    });
    try {
      await ref.read(procurementRepositoryProvider).saveRequest(widget.requestId, {
        'need_by': _needBy,
        'notes': _notes.text.trim(),
        'lines': lines,
        if (widget.requestId != null) 'version': _version,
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
    return Scaffold(
      appBar: AppBar(title: Text(widget.requestId == null ? l.pc_newRequest : l.pc_editRequest)),
      body: _busy
          ? const Center(child: CircularProgressIndicator())
          : ContentWidth(
              child: ListView(
                key: const Key('request-form'),
                padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.sm, Tokens.md, 96),
                children: [
                  Align(
                    alignment: AlignmentDirectional.centerStart,
                    child: DateButton(
                      key: const Key('request-need-by'),
                      label: l.pc_needBy,
                      value: _needBy ?? '—',
                      onPicked: (d) => setState(() => _needBy = d),
                    ),
                  ),
                  const SizedBox(height: Tokens.sm),
                  ItemLinesEditor(lines: _lines, items: _itemRows, onChanged: () => setState(() {})),
                  TextField(
                    controller: _notes,
                    maxLength: 2000,
                    decoration: InputDecoration(labelText: l.notesNoNames),
                  ),
                  if (_error != null)
                    Padding(
                      padding: const EdgeInsets.only(top: Tokens.sm),
                      child: Text(_error!, style: TextStyle(color: Theme.of(context).colorScheme.error)),
                    ),
                  const SizedBox(height: Tokens.md),
                  Align(
                    alignment: AlignmentDirectional.centerEnd,
                    child: FilledButton(
                      key: const Key('request-save'),
                      onPressed: _saving ? null : _save,
                      child: Text(l.save),
                    ),
                  ),
                ],
              ),
            ),
    );
  }
}

/// New RFQ (blank, or from a purchase request: its lines are copied) or edit an open one: title, due date,
/// suppliers to ask, and the lines (lines only until the first quote arrives).
class RFQFormPage extends ConsumerStatefulWidget {
  const RFQFormPage({super.key, this.rfqId, this.requestId});
  final String? rfqId, requestId;

  @override
  ConsumerState<RFQFormPage> createState() => _RFQFormPageState();
}

class _RFQFormPageState extends ConsumerState<RFQFormPage> {
  final _title = TextEditingController();
  final _notes = TextEditingController();
  List<StockRow> _itemRows = const [];
  List<LookupOption> _suppliers = const [];
  final _picked = <String>{};
  final _lines = <ItemLine>[];
  String? _due, _error;
  int _version = 0;
  bool _busy = true, _saving = false, _linesLocked = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _title.dispose();
    _notes.dispose();
    for (final x in _lines) {
      x.dispose();
    }
    super.dispose();
  }

  Future<void> _load() async {
    final repo = ref.read(procurementRepositoryProvider);
    try {
      final items = await _items(ref);
      final sup = await ref.read(stockRepositoryProvider).parties(kind: 'supplier');
      Map<String, dynamic>? src;
      if (widget.rfqId != null) {
        src = await repo.get('/v1/rfqs/${widget.rfqId}');
      } else if (widget.requestId != null) {
        src = await repo.get('/v1/purchase-requests/${widget.requestId}');
      }
      if (!mounted) return;
      setState(() {
        _itemRows = items;
        _suppliers = sup;
        if (src != null && widget.rfqId != null) {
          _title.text = '${src['title'] ?? ''}';
          _notes.text = '${src['notes'] ?? ''}';
          _due = src['due_on'] as String?;
          _version = (src['version'] as num?)?.toInt() ?? 1;
          for (final p in rowsOf(src['parties'])) {
            _picked.add('${p['party_id']}');
            if (!_suppliers.any((s) => s.id == p['party_id'])) {
              _suppliers = [..._suppliers, LookupOption('${p['party_id']}', '${p['name']}')];
            }
          }
          _linesLocked = rowsOf(src['quotes']).isNotEmpty;
        }
        if (src != null) _lines.addAll(_linesFrom(rowsOf(src['lines']), items));
        if (src != null && widget.rfqId == null) _due = src['need_by'] as String?;
        if (_lines.isEmpty) _lines.add(ItemLine());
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
      _picked.add(row.id);
    });
  }

  Future<void> _save() async {
    final l = AppLocalizations.of(context);
    final lines = [
      for (final x in _lines)
        if (x.toJson() case final j?) {...j, 'need_by': ?_due}..remove('note'),
    ];
    if (!_linesLocked && (lines.isEmpty || lines.length != _lines.where((x) => x.item != null).length)) {
      setState(() => _error = l.pc_needsLines);
      return;
    }
    if (_picked.isEmpty) {
      setState(() => _error = l.pc_pickSuppliers);
      return;
    }
    setState(() {
      _saving = true;
      _error = null;
    });
    try {
      final r = await ref.read(procurementRepositoryProvider).saveRFQ(widget.rfqId, {
        'title': _title.text.trim(),
        'notes': _notes.text.trim(),
        'due_on': _due,
        'party_ids': _picked.toList(),
        if (!_linesLocked) 'lines': lines,
        if (widget.requestId != null && widget.rfqId == null) 'request_id': widget.requestId,
        if (widget.rfqId != null) 'version': _version,
      });
      if (mounted) Navigator.of(context).pop(r['id'] as String?);
    } catch (e) {
      if (mounted) showStockError(context, e);
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return Scaffold(
      appBar: AppBar(title: Text(widget.rfqId == null ? l.pc_newRFQ : l.pc_editRFQ)),
      body: _busy
          ? const Center(child: CircularProgressIndicator())
          : ContentWidth(
              child: ListView(
                key: const Key('rfq-form'),
                padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.sm, Tokens.md, 96),
                children: [
                  TextField(
                    key: const Key('rfq-title'),
                    controller: _title,
                    maxLength: 120,
                    decoration: InputDecoration(labelText: l.pc_title),
                  ),
                  Align(
                    alignment: AlignmentDirectional.centerStart,
                    child: DateButton(label: l.pc_dueOn, value: _due ?? '—', onPicked: (d) => setState(() => _due = d)),
                  ),
                  ReportHeading(l.pc_suppliers),
                  Wrap(
                    spacing: Tokens.sm,
                    runSpacing: Tokens.xs,
                    children: [
                      for (final s in _suppliers)
                        FilterChip(
                          key: Key('rfq-supplier-${s.id}'),
                          label: Text(s.label, overflow: TextOverflow.ellipsis),
                          selected: _picked.contains(s.id),
                          onSelected: (v) => setState(() => v ? _picked.add(s.id) : _picked.remove(s.id)),
                        ),
                      ActionChip(
                        avatar: const Icon(Icons.person_add_alt, size: 18),
                        label: Text(l.addParty),
                        onPressed: _addSupplier,
                      ),
                    ],
                  ),
                  ReportHeading(l.pc_lines),
                  if (_linesLocked)
                    for (final x in _lines)
                      ListTile(title: Text(x.item?.name ?? '—'), trailing: Text('${x.qty.text} ${x.item?.unit ?? ''}'))
                  else
                    ItemLinesEditor(lines: _lines, items: _itemRows, notes: false, onChanged: () => setState(() {})),
                  TextField(
                    controller: _notes,
                    maxLength: 2000,
                    decoration: InputDecoration(labelText: l.notesNoNames),
                  ),
                  if (_error != null)
                    Padding(
                      padding: const EdgeInsets.only(top: Tokens.sm),
                      child: Text(_error!, style: TextStyle(color: Theme.of(context).colorScheme.error)),
                    ),
                  const SizedBox(height: Tokens.md),
                  Align(
                    alignment: AlignmentDirectional.centerEnd,
                    child: FilledButton(
                      key: const Key('rfq-save'),
                      onPressed: _saving ? null : _save,
                      child: Text(l.save),
                    ),
                  ),
                ],
              ),
            ),
    );
  }
}
