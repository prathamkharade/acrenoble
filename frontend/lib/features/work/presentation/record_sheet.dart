import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/storage/local_cache.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../farm/data/farm_repository.dart';
import '../application/work_controllers.dart';
import 'spray.dart';
import 'work_labels.dart';

/// A place the user can pick: a field or a plot, from the offline structure copy (GET /v1/sync).
class PlaceOption {
  const PlaceOption(this.key, this.id, this.label);
  final String key; // field_id | plot_id
  final String id;
  final String label;
}

List<PlaceOption> placeOptions() {
  final store = LocalCache.getJson<Map<String, dynamic>>('sync:rows') ?? const {};
  Map<String, dynamic> rows(String t) => ((store[t] as Map?) ?? const {}).cast<String, dynamic>();
  final farms = rows('farms'), fields = rows('fields'), plots = rows('plots');
  String nameOf(Map<String, dynamic> m, String? id) => ((m[id] as Map?)?['name'] as String?) ?? '';
  final out = <PlaceOption>[];
  for (final f in fields.values.whereType<Map<dynamic, dynamic>>()) {
    out.add(PlaceOption('field_id', f['id'] as String, '${nameOf(farms, f['farm_id'] as String?)} › ${f['name']}'));
    for (final p in plots.values.whereType<Map<dynamic, dynamic>>().where((p) => p['field_id'] == f['id'])) {
      out.add(PlaceOption('plot_id', p['id'] as String, '${nameOf(farms, f['farm_id'] as String?)} › ${f['name']} › ${p['name']}'));
    }
  }
  out.sort((a, b) => a.label.compareTo(b.label));
  return out;
}

/// "+ Record" quick sheet: an activity (task or done work) or a scouting observation.
/// Works offline: the record gets a client id and goes through the Outbox.
Future<void> showRecordSheet(BuildContext context, WidgetRef ref) async {
  final l = AppLocalizations.of(context);
  final canActivity = ref.read(canProvider('activities.create'));
  final canObservation = ref.read(canProvider('observations.create'));
  final kind = await showModalBottomSheet<String>(
    context: context,
    builder: (c) => SafeArea(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (canActivity)
            ListTile(
              key: const Key('record-activity'),
              leading: const Icon(Icons.task_alt_outlined),
              title: Text(l.recordActivity),
              onTap: () => Navigator.pop(c, 'activities'),
            ),
          if (canObservation)
            ListTile(
              key: const Key('record-observation'),
              leading: const Icon(Icons.bug_report_outlined),
              title: Text(l.recordObservation),
              onTap: () => Navigator.pop(c, 'observations'),
            ),
        ],
      ),
    ),
  );
  if (kind == null || !context.mounted) return;
  await Navigator.of(context).push(MaterialPageRoute<void>(builder: (_) => RecordForm(table: kind), fullscreenDialog: true));
}

class RecordForm extends ConsumerStatefulWidget {
  const RecordForm({super.key, required this.table});
  final String table; // activities | observations
  @override
  ConsumerState<RecordForm> createState() => _RecordFormState();
}

class _RecordFormState extends ConsumerState<RecordForm> {
  List<PlaceOption> _places = placeOptions();
  List<Map<String, dynamic>> _types = const [];
  PlaceOption? _place;
  String? _type;
  String _priority = 'normal';
  String _kind = 'pest';
  bool _done = false;
  DateTime? _due = DateTime.now();
  double _severity = 1;
  final _title = TextEditingController(), _notes = TextEditingController(), _count = TextEditingController();
  bool _saving = false;
  // Spray (chemical application): product from the catalogue, dose, PPE.
  List<Map<String, dynamic>> _products = const [];
  String? _product;
  bool _ppe = false;
  final _dose = TextEditingController();

  bool get _isSprayType => _types.any((t) => t['id'] == _type && t['code'] == 'spray');
  Map<String, dynamic>? get _productRow => _products.where((p) => p['id'] == _product).firstOrNull;

  bool get _isActivity => widget.table == 'activities';

  @override
  void initState() {
    super.initState();
    final repo = ref.read(farmRepositoryProvider);
    // Refresh the offline structure copy (ignore failures offline).
    unawaited(
      repo.sync().then((_) {
        if (mounted) setState(() => _places = placeOptions());
      }, onError: (_) {}),
    );
    if (_isActivity) {
      unawaited(repo.lookups('activity_type').then((v) => mounted ? setState(() => _types = v) : null, onError: (_) {}));
      unawaited(repo.chemProducts().then((v) => mounted ? setState(() => _products = v) : null, onError: (_) {}));
    }
  }

  @override
  void dispose() {
    _title.dispose();
    _notes.dispose();
    _count.dispose();
    _dose.dispose();
    super.dispose();
  }

  Future<void> _save() async {
    final l = AppLocalizations.of(context);
    if (_place == null || (_isActivity && _type == null)) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(_place == null ? l.choosePlace : l.activityType)));
      return;
    }
    final dose = double.tryParse(_dose.text.trim().replaceAll(',', '.'));
    if (_isSprayType && _product != null) {
      final max = (_productRow?['attrs'] as Map?)?['dose_max'] as num?;
      String? problem;
      if (_dose.text.trim().isNotEmpty && (dose == null || dose <= 0)) problem = l.doseInvalid;
      if (dose != null && max != null && dose > max) problem = l.doseAboveMax('$max');
      if (_done && !_ppe) problem = l.ppeRequired;
      if (problem != null) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(problem)));
        return;
      }
    }
    setState(() => _saving = true);
    final body = <String, dynamic>{
      _place!.key: _place!.id,
      if (_notes.text.trim().isNotEmpty) 'notes': _notes.text.trim(),
      if (_isActivity) ...{
        'type': _type,
        if (_title.text.trim().isNotEmpty) 'title': _title.text.trim(),
        'priority': _priority,
        'status': _done ? 'done' : 'todo',
        if (_isSprayType && _product != null)
          'chem': {
            'product_id': _product,
            'dose': ?dose,
            if ((_productRow?['attrs'] as Map?)?['dose_unit'] != null) 'dose_unit': (_productRow!['attrs'] as Map)['dose_unit'],
            'ppe_confirmed': _ppe,
          },
        if (!_done && _due != null) 'due_at': DateTime(_due!.year, _due!.month, _due!.day, 18).toUtc().toIso8601String(),
      } else ...{
        'kind': _kind,
        'severity': _severity.round(),
        if (int.tryParse(_count.text.trim()) != null) 'count': int.parse(_count.text.trim()),
      },
    };
    try {
      final r = await ref.read(workListProvider(widget.table).notifier).record(body);
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(r.pending ? l.savedOffline : l.saved)));
      if (_isActivity) unawaited(ref.read(todayProvider.notifier).refresh());
      Navigator.pop(context);
    } catch (e) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final lang = Localizations.localeOf(context).languageCode;
    return Scaffold(
      appBar: AppBar(
        title: Text(_isActivity ? l.recordActivity : l.recordObservation),
        actions: [TextButton(key: const Key('record-save'), onPressed: _saving ? null : _save, child: Text(l.save))],
      ),
      body: ListView(
        padding: const EdgeInsets.all(Tokens.md),
        children: [
          DropdownButtonFormField<PlaceOption>(
            key: const Key('record-place'),
            isExpanded: true,
            initialValue: _place,
            decoration: InputDecoration(labelText: l.place, helperText: _places.isEmpty ? l.choosePlace : null),
            items: [
              for (final p in _places)
                DropdownMenuItem(
                  value: p,
                  child: Text(p.label, overflow: TextOverflow.ellipsis),
                ),
            ],
            onChanged: (v) => setState(() => _place = v),
          ),
          const SizedBox(height: Tokens.md),
          if (_isActivity) ...[
            DropdownButtonFormField<String>(
              key: const Key('record-type'),
              isExpanded: true,
              initialValue: _type,
              decoration: InputDecoration(labelText: l.activityType),
              items: [
                for (final t in _types)
                  DropdownMenuItem(
                    value: t['id'] as String,
                    child: Text(((t['labels'] as Map?)?[lang] ?? (t['labels'] as Map?)?['en'] ?? t['code']).toString()),
                  ),
              ],
              onChanged: (v) => setState(() => _type = v),
            ),
            if (_isSprayType) ...[
              DropdownButtonFormField<String>(
                key: const Key('record-product'),
                isExpanded: true,
                initialValue: _product,
                decoration: InputDecoration(
                  labelText: l.product,
                  helperText: labelSummary(l, (_productRow?['attrs'] as Map?)?.cast<String, dynamic>()),
                  helperMaxLines: 2,
                ),
                items: [
                  for (final p in _products)
                    DropdownMenuItem(
                      value: p['id'] as String,
                      child: Text(p['name'] as String, overflow: TextOverflow.ellipsis),
                    ),
                ],
                onChanged: (v) => setState(() => _product = v),
              ),
              TextField(
                key: const Key('record-dose'),
                controller: _dose,
                keyboardType: const TextInputType.numberWithOptions(decimal: true),
                decoration: InputDecoration(labelText: l.dose, suffixText: (_productRow?['attrs'] as Map?)?['dose_unit'] as String?),
              ),
              CheckboxListTile(
                key: const Key('record-ppe'),
                contentPadding: EdgeInsets.zero,
                secondary: const Icon(Icons.health_and_safety_outlined),
                title: Text(l.ppeConfirm),
                value: _ppe,
                onChanged: (v) => setState(() => _ppe = v ?? false),
              ),
            ],
            TextField(
              key: const Key('record-title'),
              controller: _title,
              decoration: InputDecoration(labelText: l.taskTitle),
            ),
            const SizedBox(height: Tokens.md),
            SwitchListTile(
              key: const Key('record-done'),
              contentPadding: EdgeInsets.zero,
              title: Text(l.alreadyDone),
              value: _done,
              onChanged: (v) => setState(() => _done = v),
            ),
            if (!_done) ...[
              DropdownButtonFormField<String>(
                initialValue: _priority,
                decoration: InputDecoration(labelText: l.priority),
                items: [for (final p in priorities) DropdownMenuItem(value: p, child: Text(priorityLabel(l, p)))],
                onChanged: (v) => setState(() => _priority = v ?? 'normal'),
              ),
              ListTile(
                contentPadding: EdgeInsets.zero,
                leading: const Icon(Icons.event_outlined),
                title: Text(l.dueDate),
                subtitle: Text(_due == null ? l.noDueDate : MaterialLocalizations.of(context).formatMediumDate(_due!)),
                onTap: () async {
                  final d = await showDatePicker(
                    context: context,
                    initialDate: _due ?? DateTime.now(),
                    firstDate: DateTime.now().subtract(const Duration(days: 365)),
                    lastDate: DateTime.now().add(const Duration(days: 730)),
                  );
                  if (d != null) setState(() => _due = d);
                },
              ),
            ],
          ] else ...[
            DropdownButtonFormField<String>(
              key: const Key('record-kind'),
              initialValue: _kind,
              decoration: InputDecoration(labelText: l.kindLabel),
              items: [for (final k in observationKinds) DropdownMenuItem(value: k, child: Text(kindLabel(l, k)))],
              onChanged: (v) => setState(() => _kind = v ?? 'pest'),
            ),
            const SizedBox(height: Tokens.md),
            Text('${l.severity}: ${_severity.round()}'),
            Slider(value: _severity, min: 0, max: 4, divisions: 4, label: '${_severity.round()}', onChanged: (v) => setState(() => _severity = v)),
            TextField(
              controller: _count,
              keyboardType: TextInputType.number,
              decoration: InputDecoration(labelText: l.count),
            ),
          ],
          const SizedBox(height: Tokens.md),
          TextField(
            controller: _notes,
            maxLines: 3,
            decoration: InputDecoration(labelText: l.notesNoNames),
          ),
        ],
      ),
    );
  }
}
