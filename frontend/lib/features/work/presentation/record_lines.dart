import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../l10n/gen/app_localizations.dart';

/// One choice in a line dialog (an item, a worker, a machine).
class LineOption {
  const LineOption(this.id, this.label, {this.unit});
  final String id, label;
  final String? unit;
}

/// A number field of a line dialog: JSON key and label. At least one field of a line must be filled.
class LineField {
  const LineField(this.key, this.label, {this.max});
  final String key, label;
  final num? max;
}

/// Asks for one activity line: what (option) and how much (numbers). Returns the line JSON plus `_label`
/// (shown as a chip in the form, not sent), or null when cancelled.
Future<Map<String, dynamic>?> showLineDialog(
  BuildContext context, {
  required String title,
  required String optionKey,
  required String optionLabel,
  required List<LineOption> options,
  required List<LineField> fields,
}) {
  return showDialog<Map<String, dynamic>>(
    context: context,
    builder: (_) => _LineDialog(title, optionKey, optionLabel, options, fields),
  );
}

class _LineDialog extends StatefulWidget {
  const _LineDialog(this.title, this.optionKey, this.optionLabel, this.options, this.fields);
  final String title, optionKey, optionLabel;
  final List<LineOption> options;
  final List<LineField> fields;
  @override
  State<_LineDialog> createState() => _LineDialogState();
}

class _LineDialogState extends State<_LineDialog> {
  LineOption? _option;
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
      parts.add('$v ${f.key == 'qty' ? (_option?.unit ?? '') : f.label}'.trim());
    }
    if (_option == null || out.isEmpty) {
      setState(() => _error = _option == null ? widget.optionLabel : widget.fields.first.label);
      return;
    }
    Navigator.pop(context, {
      widget.optionKey: _option!.id,
      ...out,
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
            onChanged: (v) => setState(() => _option = v),
          ),
          for (final f in widget.fields)
            TextField(
              key: Key('line-${f.key}'),
              controller: _ctrls[f.key],
              keyboardType: const TextInputType.numberWithOptions(decimal: true),
              decoration: InputDecoration(labelText: f.label, suffixText: f.key == 'qty' ? _option?.unit : null),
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
