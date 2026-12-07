import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../stock/presentation/stock_forms.dart' show entryUnitLabel, entryUnits;

/// One choice in a line dialog (an item, a worker, a machine).
class LineOption {
  const LineOption(this.id, this.label, {this.unit, this.json = const {}});
  final String id, label;
  final String? unit;

  /// The picked row (an item: unit, pack, density), for [LineUnits].
  final Map<String, dynamic> json;
}

/// A number field of a line dialog: JSON key and label. At least one field of a line must be filled.
class LineField {
  const LineField(this.key, this.label, {this.max});
  final String key, label;
  final num? max;
}

/// Line kinds of an activity: inputs (stock items), labour, machine, resources (energy / fuel).
const lineKinds = ['inputs', 'labour', 'machine', 'resources'];

/// Asks for one line of [kind] (see [lineKinds]) from the picked rows; the cost of an energy/fuel line is
/// asked only with [seeMoney]. Inputs take any unit the item allows (its family, its pack, by density).
Future<Map<String, dynamic>?> askLine(
  BuildContext context,
  String kind, {
  List<Map<String, dynamic>> items = const [],
  List<Map<String, dynamic>> people = const [],
  List<Map<String, dynamic>> assets = const [],
  bool seeMoney = false,
}) {
  final l = AppLocalizations.of(context);
  final (title, key, label, options, fields, LineUnits? units) = switch (kind) {
    'inputs' => (
      l.addInput,
      'item_id',
      l.inputItem,
      [
        for (final i in items)
          LineOption(i['id'] as String, i['name'] as String? ?? '', unit: i['unit'] as String?, json: i),
      ],
      [LineField('qty', l.quantity)],
      (LineOption o) => [for (final u in entryUnits(o.json)) (u, entryUnitLabel(l, o.json, u))],
    ),
    'labour' => (
      l.addWorker,
      'person_id',
      l.worker,
      [for (final p in people) LineOption(p['id'] as String, p['name'] as String? ?? '')],
      [LineField('hours', l.hoursField, max: 24), LineField('units', l.piecesField)],
      null,
    ),
    'machine' => (
      l.addMachine,
      'asset_id',
      l.machine,
      [for (final a in assets) LineOption(a['id'] as String, a['name'] as String? ?? '')],
      [LineField('hours', l.hoursField, max: 24), LineField('fuel_l', l.fuelLitres)],
      null,
    ),
    _ => (
      l.addFuel,
      'kind',
      l.resourceKind,
      [LineOption('fuel', l.fuelLine, unit: 'l'), LineOption('energy', l.energyLine, unit: 'kWh')],
      [LineField('qty', l.quantity), if (seeMoney) LineField('cost', l.costLabel)],
      (LineOption o) => o.id == 'energy' ? const [('kwh', 'kWh')] : const [('l', 'l'), ('ml', 'ml')],
    ),
  };
  return showLineDialog(
    context,
    title: title,
    optionKey: key,
    optionLabel: label,
    options: options,
    fields: fields,
    units: units,
  );
}

/// Units the `qty` of a line may be typed in for one option: (code, label); the first is the default.
typedef LineUnits = List<(String, String)> Function(LineOption option);

/// Asks for one activity line: what (option) and how much (numbers). With [units], a unit picker follows
/// the option and `unit` is sent (the server converts to the item's unit). Returns the line JSON plus
/// `_label` (shown as a chip in the form, not sent), or null when cancelled.
Future<Map<String, dynamic>?> showLineDialog(
  BuildContext context, {
  required String title,
  required String optionKey,
  required String optionLabel,
  required List<LineOption> options,
  required List<LineField> fields,
  LineUnits? units,
}) {
  return showDialog<Map<String, dynamic>>(
    context: context,
    builder: (_) => _LineDialog(title, optionKey, optionLabel, options, fields, units),
  );
}

class _LineDialog extends StatefulWidget {
  const _LineDialog(this.title, this.optionKey, this.optionLabel, this.options, this.fields, this.units);
  final String title, optionKey, optionLabel;
  final List<LineOption> options;
  final List<LineField> fields;
  final LineUnits? units;
  @override
  State<_LineDialog> createState() => _LineDialogState();
}

class _LineDialogState extends State<_LineDialog> {
  LineOption? _option;
  String? _unit;
  List<(String, String)> get _units => _option == null ? const [] : (widget.units?.call(_option!) ?? const []);
  String? get _unitLabel => _units.where((u) => u.$1 == _unit).firstOrNull?.$2 ?? _option?.unit;
  late final _ctrls = {for (final f in widget.fields) f.key: TextEditingController()};
  String? _error;

  @override
  void dispose() {
    for (final c in _ctrls.values) {
      c.dispose();
    }
    super.dispose();
  }

  void _ok() {
    final l = AppLocalizations.of(context);
    final out = <String, dynamic>{};
    final parts = <String>[];
    for (final f in widget.fields) {
      final t = _ctrls[f.key]!.text.trim().replaceAll(',', '.');
      if (t.isEmpty) continue;
      final v = num.tryParse(t);
      if (v == null || v <= 0 || (f.max != null && v > f.max!)) {
        setState(() => _error = '${f.label}: ${l.doseInvalid}');
        return;
      }
      out[f.key] = v;
      parts.add('$v ${f.key == 'qty' ? (_unitLabel ?? '') : f.label}'.trim());
    }
    if (_option == null || out.isEmpty) {
      setState(() => _error = _option == null ? widget.optionLabel : widget.fields.first.label);
      return;
    }
    Navigator.pop(context, {
      widget.optionKey: _option!.id,
      ...out,
      if (_unit != null && (widget.units != null)) 'unit': _unit,
      '_label': '${_option!.label} · ${parts.join(', ')}',
    });
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return AlertDialog(
      title: Text(widget.title),
      scrollable: true,
      content: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (widget.options.isEmpty) Text(l.notAvailableOffline),
          DropdownButtonFormField<LineOption>(
            key: const Key('line-option'),
            isExpanded: true,
            initialValue: _option,
            decoration: InputDecoration(labelText: widget.optionLabel),
            items: [
              for (final o in widget.options)
                DropdownMenuItem(
                  value: o,
                  child: Text(o.label, overflow: TextOverflow.ellipsis),
                ),
            ],
            onChanged: (v) => setState(() {
              _option = v;
              _unit = _units.firstOrNull?.$1;
            }),
          ),
          if (_units.length > 1)
            DropdownButtonFormField<String>(
              key: ValueKey('line-unit-${_option?.id}'),
              isExpanded: true,
              initialValue: _unit,
              decoration: InputDecoration(labelText: l.unit),
              items: [
                for (final (code, label) in _units)
                  DropdownMenuItem(value: code, child: Text(label, overflow: TextOverflow.ellipsis)),
              ],
              onChanged: (v) => setState(() => _unit = v ?? _unit),
            ),
          for (final f in widget.fields)
            TextField(
              key: Key('line-${f.key}'),
              controller: _ctrls[f.key],
              keyboardType: const TextInputType.numberWithOptions(decimal: true),
              decoration: InputDecoration(labelText: f.label, suffixText: f.key == 'qty' ? _unitLabel : null),
            ),
          if (_error != null)
            Padding(
              padding: const EdgeInsets.only(top: Tokens.sm),
              child: Text(_error!, style: TextStyle(color: Theme.of(context).colorScheme.error)),
            ),
        ],
      ),
      actions: [
        TextButton(onPressed: () => Navigator.pop(context), child: Text(l.cancel)),
        FilledButton(key: const Key('line-ok'), onPressed: _ok, child: Text(l.save)),
      ],
    );
  }
}

/// Lets the user tick extra places (same farm as the main one) for a multi-place record.
Future<Set<String>?> showMorePlaces(BuildContext context, List<(String, String)> places, Set<String> chosen) {
  final l = AppLocalizations.of(context);
  final sel = {...chosen};
  return showDialog<Set<String>>(
    context: context,
    builder: (c) => StatefulBuilder(
      builder: (c, set) => AlertDialog(
        title: Text(l.morePlaces),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            for (final (key, label) in places)
              CheckboxListTile(
                key: Key('more-place-$key'),
                contentPadding: EdgeInsets.zero,
                title: Text(label, overflow: TextOverflow.ellipsis, maxLines: 2),
                value: sel.contains(key),
                onChanged: (v) => set(() => v == true ? sel.add(key) : sel.remove(key)),
              ),
          ],
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(c), child: Text(l.cancel)),
          FilledButton(key: const Key('more-places-ok'), onPressed: () => Navigator.pop(c, sel), child: Text(l.save)),
        ],
      ),
    ),
  );
}
