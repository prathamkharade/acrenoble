import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/theme/app_theme.dart';
import '../../l10n/gen/app_localizations.dart';

/// What a [FieldSpec] edits. Values go to the API as: text → String, number → num, integer → int,
/// date → 'YYYY-MM-DD', choice/ref → the option id, refs → list of ids, toggle → bool, lines → list of strings.
enum FieldKind { text, multiline, number, integer, date, choice, ref, refs, toggle, lines }

typedef FieldOptions = List<(String, String)>;

/// One field of a [RecordForm]: API key, label, kind and (for choice/ref/refs) where the options come from.
class FieldSpec {
  const FieldSpec(
    this.key,
    this.label,
    this.kind, {
    this.required = false,
    this.options,
    this.load,
    this.helper,
    this.min,
    this.max,
    this.createOnly = false,
  });

  final String key, label;
  final FieldKind kind;
  final bool required;

  /// Fixed options (choice) or a loader (ref, refs, choice from a lookup list).
  final FieldOptions? options;
  final Future<FieldOptions> Function()? load;
  final String? helper;
  final num? min, max;

  /// Shown only when creating (the server refuses it on edit).
  final bool createOnly;
}

String ymd(DateTime d) => '${d.year}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';

/// Opens [RecordForm] full screen. Returns the body to send (create: every set field; edit: only changed
/// fields, cleared ones as null), `{'_delete': true}` when the user chose Delete, or null on cancel.
/// [initial] without [creating] means editing that row; pass `creating: true` to prefill a new record with defaults
/// (every set field is then returned and create-only fields are shown).
Future<Map<String, dynamic>?> showRecordForm(
  BuildContext context, {
  required String title,
  required List<FieldSpec> fields,
  Map<String, dynamic>? initial,
  bool canDelete = false,
  String keyPrefix = 'form',
  bool creating = false,
}) => Navigator.of(context).push<Map<String, dynamic>>(
  MaterialPageRoute(
    fullscreenDialog: true,
    builder: (_) => RecordForm(
      title: title,
      fields: fields,
      initial: initial,
      canDelete: canDelete,
      keyPrefix: keyPrefix,
      creating: creating,
    ),
  ),
);

/// A generic create/edit form driven by [FieldSpec]s; used by the records, assets and sensors screens.
class RecordForm extends StatefulWidget {
  const RecordForm({
    super.key,
    required this.title,
    required this.fields,
    this.initial,
    this.canDelete = false,
    this.keyPrefix = 'form',
    this.creating = false,
  });

  /// A new record prefilled from [initial] (defaults), not an edit of it.
  final bool creating;
  final String title;
  final List<FieldSpec> fields;
  final Map<String, dynamic>? initial;
  final bool canDelete;
  final String keyPrefix;

  @override
  State<RecordForm> createState() => _RecordFormState();
}

class _RecordFormState extends State<RecordForm> {
  final _form = GlobalKey<FormState>();
  final _text = <String, TextEditingController>{};
  final _values = <String, dynamic>{};
  final _options = <String, FieldOptions>{};
  final _loadErrors = <String, bool>{};

  bool get _editing => widget.initial != null && !widget.creating;

  List<FieldSpec> get _shown => [
    for (final f in widget.fields)
      if (!(f.createOnly && _editing)) f,
  ];

  @override
  void initState() {
    super.initState();
    final init = widget.initial ?? const {};
    for (final f in widget.fields) {
      final v = init[f.key];
      switch (f.kind) {
        case FieldKind.text || FieldKind.multiline || FieldKind.number || FieldKind.integer:
          _text[f.key] = TextEditingController(text: v == null ? '' : _numText(v as Object));
        case FieldKind.lines:
          _text[f.key] = TextEditingController(text: v is List ? v.join('\n') : '');
        case FieldKind.refs:
          _values[f.key] = v is List ? [for (final x in v) '$x'] : <String>[];
        case FieldKind.toggle:
          _values[f.key] = v == true;
        default:
          _values[f.key] = v?.toString();
      }
      if (f.options != null) _options[f.key] = f.options!;
      if (f.load != null) _load(f);
    }
  }

  static String _numText(Object v) =>
      v is num && v == v.roundToDouble() && v.abs() < 1e15 ? v.toInt().toString() : v.toString();

  Future<void> _load(FieldSpec f) async {
    try {
      final o = await f.load!();
      if (mounted) setState(() => _options[f.key] = o);
    } catch (_) {
      if (mounted) setState(() => _loadErrors[f.key] = true);
    }
  }

  @override
  void dispose() {
    for (final c in _text.values) {
      c.dispose();
    }
    super.dispose();
  }

  dynamic _value(FieldSpec f) {
    switch (f.kind) {
      case FieldKind.text || FieldKind.multiline:
        final s = _text[f.key]!.text.trim();
        return s.isEmpty ? null : s;
      case FieldKind.number:
        return num.tryParse(_text[f.key]!.text.trim().replaceAll(',', '.'));
      case FieldKind.integer:
        return int.tryParse(_text[f.key]!.text.trim());
      case FieldKind.lines:
        return [
          for (final s in _text[f.key]!.text.split('\n'))
            if (s.trim().isNotEmpty) s.trim(),
        ];
      default:
        return _values[f.key];
    }
  }

  bool _same(Object? a, Object? b) {
    if (a is List && b is List) return a.length == b.length && [for (var i = 0; i < a.length; i++) '${a[i]}' == '${b[i]}'].every((x) => x);
    if (a is num && b is num) return a == b;
    bool blank(Object? x) => x == null || x == '' || (x is List && x.isEmpty);
    if (blank(a) && blank(b)) return true;
    return '$a' == '$b';
  }

  void _save() {
    if (!(_form.currentState?.validate() ?? false)) return;
    final out = <String, dynamic>{};
    for (final f in _shown) {
      final v = _value(f);
      if (_editing) {
        if (!_same(v, widget.initial![f.key])) out[f.key] = v;
      } else if (v != null && !(v is List && v.isEmpty)) {
        out[f.key] = v;
      }
    }
    Navigator.of(context).pop(out);
  }

  Future<void> _delete() async {
    final l = AppLocalizations.of(context);
    final ok = await showDialog<bool>(
      context: context,
      builder: (dc) => AlertDialog(
        title: Text(l.deleteRecordQ),
        actions: [
          TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
          FilledButton(
            key: Key('${widget.keyPrefix}-delete-yes'),
            onPressed: () => Navigator.of(dc).pop(true),
            child: Text(l.delete),
          ),
        ],
      ),
    );
    if (ok == true && mounted) Navigator.of(context).pop({'_delete': true});
  }

  String? _check(FieldSpec f, String? s) {
    final l = AppLocalizations.of(context);
    final t = (s ?? '').trim();
    if (t.isEmpty) return f.required ? l.required : null;
    if (f.kind == FieldKind.number || f.kind == FieldKind.integer) {
      final n = f.kind == FieldKind.integer ? int.tryParse(t) : num.tryParse(t.replaceAll(',', '.'));
      if (n == null) return l.invalidNumber;
      if ((f.min != null && n < f.min!) || (f.max != null && n > f.max!)) return l.outOfRange;
    }
    return null;
  }

  Widget _field(FieldSpec f) {
    final l = AppLocalizations.of(context);
    final key = Key('${widget.keyPrefix}-${f.key}');
    final deco = InputDecoration(
      labelText: f.required ? '${f.label} *' : f.label,
      helperText: f.helper,
      helperMaxLines: 3,
    );
    switch (f.kind) {
      case FieldKind.text || FieldKind.multiline || FieldKind.lines:
        final multi = f.kind != FieldKind.text;
        return TextFormField(
          key: key,
          controller: _text[f.key],
          minLines: multi ? 2 : 1,
          maxLines: multi ? 8 : 1,
          decoration: f.kind == FieldKind.lines ? deco.copyWith(helperText: f.helper ?? l.onePerLine) : deco,
          validator: (s) => _check(f, s),
        );
      case FieldKind.number || FieldKind.integer:
        return TextFormField(
          key: key,
          controller: _text[f.key],
          keyboardType: TextInputType.numberWithOptions(decimal: f.kind == FieldKind.number, signed: (f.min ?? 0) < 0),
          inputFormatters: [FilteringTextInputFormatter.allow(RegExp(r'[-0-9.,]'))],
          decoration: deco,
          validator: (s) => _check(f, s),
        );
      case FieldKind.date:
        final v = _values[f.key] as String?;
        return FormField<String>(
          key: key,
          initialValue: v,
          validator: (_) => f.required && (_values[f.key] == null) ? l.required : null,
          builder: (st) => InputDecorator(
            decoration: deco.copyWith(errorText: st.errorText),
            child: Row(
              children: [
                Expanded(
                  child: InkWell(
                    onTap: () async {
                      final now = DateTime.now();
                      final d = await showDatePicker(
                        context: context,
                        initialDate: DateTime.tryParse(_values[f.key] as String? ?? '') ?? now,
                        firstDate: DateTime(2000),
                        lastDate: DateTime(now.year + 30),
                      );
                      if (d != null) setState(() => _values[f.key] = ymd(d));
                    },
                    child: Text((_values[f.key] as String?)?.substring(0, 10) ?? l.pickDate),
                  ),
                ),
                if (_values[f.key] != null && !f.required)
                  IconButton(
                    tooltip: l.clear,
                    visualDensity: VisualDensity.compact,
                    icon: const Icon(Icons.clear, size: 18),
                    onPressed: () => setState(() => _values[f.key] = null),
                  ),
              ],
            ),
          ),
        );
      case FieldKind.toggle:
        return SwitchListTile(
          key: key,
          contentPadding: EdgeInsets.zero,
          title: Text(f.label),
          subtitle: f.helper == null ? null : Text(f.helper!),
          value: _values[f.key] as bool,
          onChanged: (v) => setState(() => _values[f.key] = v),
        );
      case FieldKind.choice || FieldKind.ref:
        final opts = _options[f.key];
        if (opts == null) {
          return InputDecorator(
            decoration: deco,
            child: _loadErrors[f.key] == true ? Text(l.couldNotLoad) : const LinearProgressIndicator(),
          );
        }
        final cur = _values[f.key] as String?;
        final items = [
          if (cur != null && !opts.any((o) => o.$1 == cur)) (cur, cur),
          ...opts,
        ];
        return DropdownButtonFormField<String?>(
          key: key,
          initialValue: cur,
          isExpanded: true,
          decoration: deco,
          items: [
            if (!f.required) DropdownMenuItem<String?>(value: null, child: Text(l.none)),
            for (final (id, label) in items)
              DropdownMenuItem<String?>(
                value: id,
                child: Text(label, overflow: TextOverflow.ellipsis),
              ),
          ],
          validator: (v) => f.required && v == null ? l.required : null,
          onChanged: (v) => setState(() => _values[f.key] = v),
        );
      case FieldKind.refs:
        final opts = _options[f.key];
        final sel = (_values[f.key] as List).cast<String>();
        return InputDecorator(
          key: key,
          decoration: deco,
          child: opts == null
              ? (_loadErrors[f.key] == true ? Text(l.couldNotLoad) : const LinearProgressIndicator())
              : Wrap(
                  spacing: Tokens.xs,
                  runSpacing: Tokens.xs,
                  children: [
                    for (final (id, label) in opts)
                      FilterChip(
                        key: Key('${widget.keyPrefix}-${f.key}-$id'),
                        label: ConstrainedBox(
                          // long names must not push the chip past the screen edge
                          constraints: BoxConstraints(maxWidth: MediaQuery.sizeOf(context).width * 0.6),
                          child: Text(label, overflow: TextOverflow.ellipsis),
                        ),
                        selected: sel.contains(id),
                        onSelected: (on) => setState(() => _values[f.key] = on ? [...sel, id] : [...sel]
                          ..remove(id)),
                      ),
                  ],
                ),
        );
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return Scaffold(
      appBar: AppBar(
        title: Text(widget.title, overflow: TextOverflow.ellipsis),
        actions: [
          if (widget.canDelete && _editing)
            IconButton(
              key: Key('${widget.keyPrefix}-delete'),
              tooltip: l.delete,
              icon: const Icon(Icons.delete_outline),
              onPressed: _delete,
            ),
        ],
      ),
      body: SafeArea(
        child: Form(
          key: _form,
          child: Center(
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 640),
              child: ListView(
                padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.md, Tokens.md, 96),
                children: [
                  for (final f in _shown)
                    Padding(padding: const EdgeInsets.only(bottom: Tokens.md), child: _field(f)),
                ],
              ),
            ),
          ),
        ),
      ),
      bottomNavigationBar: SafeArea(
        child: Padding(
          padding: const EdgeInsets.all(Tokens.sm),
          child: OverflowBar(
            alignment: MainAxisAlignment.end,
            overflowAlignment: OverflowBarAlignment.end,
            spacing: Tokens.sm,
            children: [
              TextButton(onPressed: () => Navigator.of(context).pop(), child: Text(l.cancel)),
              FilledButton(key: Key('${widget.keyPrefix}-save'), onPressed: _save, child: Text(l.save)),
            ],
          ),
        ),
      ),
    );
  }
}
