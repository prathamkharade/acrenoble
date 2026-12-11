import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/adaptive_fab.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../application/records_controllers.dart';
import '../data/records_repository.dart';
import 'damage_labels.dart' show eventFromReasons, eventLabel, weatherEvents;
import 'documents.dart';
import 'record_specs.dart';

void _snack(BuildContext context, String text) =>
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text)));

String _ymd(DateTime d) => '${d.year}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';

const _incidentKinds = ['accident', 'theft', 'fire', 'flood', 'weather', 'spill', 'outbreak', 'power', 'other'];
const _severities = ['low', 'medium', 'high', 'critical'];
const _knowledgeKinds = ['sop', 'protocol', 'manual', 'training', 'lesson'];
const _wasteUnits = ['kg', 'quintal', 't', 'l', 'pcs'];

/// More → Records & cover: who is away (marking someone away moves their open tasks to a backup),
/// SOPs/lessons (read offline), documents vault (expiry), incidents and waste (both recorded offline).
class RecordsPage extends ConsumerStatefulWidget {
  const RecordsPage({super.key});

  @override
  ConsumerState<RecordsPage> createState() => _RecordsPageState();
}

class _RecordsPageState extends ConsumerState<RecordsPage> with TickerProviderStateMixin {
  TabController? _tc;
  List<String> _tabs = const [];

  @override
  void dispose() {
    _tc?.dispose();
    super.dispose();
  }

  String _kindLabel(AppLocalizations l, String k) => switch (k) {
    'sop' => l.kSop,
    'protocol' => l.kProtocol,
    'manual' => l.kManual,
    'training' => l.kTraining,
    _ => l.kLesson,
  };

  String _incidentLabel(AppLocalizations l, String k) => switch (k) {
    'accident' => l.incAccident,
    'theft' => l.incTheft,
    'fire' => l.incFire,
    'flood' => l.incFlood,
    'weather' => l.incWeather,
    'spill' => l.incSpill,
    'outbreak' => l.incOutbreak,
    'power' => l.incPower,
    _ => l.incOther,
  };

  String _severityLabel(AppLocalizations l, String k) => switch (k) {
    'medium' => l.sevMedium,
    'high' => l.sevHigh,
    'critical' => l.sevCritical,
    _ => l.sevLow,
  };

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final tabs = [
      if (ref.watch(canProvider('cover.view'))) 'away',
      if (ref.watch(canProvider('knowledge.view'))) 'sops',
      if (ref.watch(canProvider('documents.view'))) 'documents',
      if (ref.watch(canProvider('risks.view'))) 'incidents',
      if (ref.watch(canProvider('waste.view'))) 'waste',
      if (ref.watch(canProvider('compliance.view'))) 'certs',
      if (ref.watch(canProvider('compliance.view'))) 'inspections',
      if (ref.watch(canProvider('risks.view'))) 'risks',
      if (ref.watch(canProvider('ecology.view'))) 'ecology',
      if (ref.watch(canProvider('knowledge.view'))) 'training',
      if (ref.watch(canProvider('cover.view'))) 'cover',
    ];
    if (tabs.join() != _tabs.join()) {
      _tc?.dispose();
      _tc = TabController(length: tabs.length, vsync: this)..addListener(() => setState(() {}));
      _tabs = tabs;
    }
    final current = tabs.isEmpty ? '' : tabs[_tc!.index];
    final fab = switch (current) {
      'away' when ref.watch(canProvider('cover.create')) => AdaptiveFab(
        key: const Key('records-away'),
        onPressed: _markAway,
        icon: Icons.event_busy_outlined,
        label: l.markAway,
      ),
      'sops' when ref.watch(canProvider('knowledge.create')) => AdaptiveFab(
        key: const Key('records-sop'),
        onPressed: _addSop,
        icon: Icons.add,
        label: l.addSop,
      ),
      'incidents' when ref.watch(canProvider('risks.create')) => AdaptiveFab(
        key: const Key('records-incident'),
        onPressed: _reportIncident,
        icon: Icons.report_outlined,
        label: l.reportIncident,
      ),
      'waste' when ref.watch(canProvider('waste.create')) => AdaptiveFab(
        key: const Key('records-waste'),
        onPressed: _recordWaste,
        icon: Icons.recycling,
        label: l.recordWaste,
      ),
      'documents' when ref.watch(canProvider('documents.create')) => AdaptiveFab(
        key: const Key('records-document'),
        onPressed: () => uploadDocument(context, ref),
        icon: Icons.upload_file_outlined,
        label: l.uploadDocument,
      ),
      final t when _entities.containsKey(t) && ref.watch(canProvider('${_entities[t]!.module}.create')) => AdaptiveFab(
        key: Key('records-add-$t'),
        onPressed: () => _edit(t, null),
        icon: Icons.add,
        label: l.add,
      ),
      _ => null,
    };
    final today = _ymd(DateTime.now());
    return Scaffold(
      appBar: AppBar(
        title: Text(l.records),
        bottom: TabBar(
          controller: _tc,
          isScrollable: true,
          tabAlignment: TabAlignment.start,
          tabs: [
            for (final t in tabs)
              Tab(
                text: switch (t) {
                  'away' => l.absences,
                  'sops' => l.knowledge,
                  'documents' => l.documents,
                  'incidents' => l.incidents,
                  'waste' => l.waste,
                  'certs' => l.certifications,
                  'inspections' => l.inspections,
                  'risks' => l.risks,
                  'ecology' => l.ecology,
                  'training' => l.training,
                  _ => l.coverPlans,
                },
              ),
          ],
        ),
      ),
      floatingActionButton: fab,
      body: TabBarView(
        controller: _tc,
        children: [
          for (final t in tabs)
            switch (t) {
              'away' => _List(
                path: '/v1/absences',
                empty: EmptyState(icon: Icons.event_available_outlined, title: l.noAbsences),
                item: (c, r) => Card(
                  child: ListTile(
                    key: Key('absence-${r.s('user_name')}'),
                    leading: const Icon(Icons.event_busy_outlined),
                    title: Text(r.s('user_name'), overflow: TextOverflow.ellipsis),
                    subtitle: Text(
                      [
                        '${r.s('from_date')} – ${r.s('to_date')}',
                        if (r.s('cover_name').isNotEmpty) l.coverBy(r.s('cover_name')),
                      ].join(' · '),
                    ),
                  ),
                ),
              ),
              'sops' => _List(
                path: '/v1/knowledge',
                empty: EmptyState(icon: Icons.menu_book_outlined, title: l.noKnowledge),
                item: (c, r) => Card(
                  child: ListTile(
                    key: Key('sop-${r.s('title')}'),
                    leading: const Icon(Icons.menu_book_outlined),
                    title: Text(r.s('title'), overflow: TextOverflow.ellipsis),
                    subtitle: Text(_kindLabel(l, r.s('kind'))),
                    onTap: () => _read(r),
                  ),
                ),
              ),
              'documents' => _List(
                path: '/v1/documents',
                empty: EmptyState(icon: Icons.folder_outlined, title: l.noDocuments),
                item: (c, r) {
                  final exp = r.s('expires_on');
                  final expired = exp.isNotEmpty && exp.compareTo(today) < 0;
                  return Card(
                    child: ListTile(
                      key: Key('document-${r.s('title')}'),
                      leading: Icon(expired ? Icons.warning_amber_outlined : Icons.description_outlined),
                      title: Text(r.s('title'), overflow: TextOverflow.ellipsis),
                      subtitle: exp.isEmpty ? null : Text(expired ? l.expiredOn(exp) : l.expiresOn(exp)),
                      onTap: () => openDocument(context, ref, r.json),
                    ),
                  );
                },
              ),
              'incidents' => _List(
                path: '/v1/incidents',
                header: ref.watch(canProvider('risks.create')) ? _WeatherSuggestions(onRecord: _recordSuggestion) : null,
                empty: EmptyState(icon: Icons.health_and_safety_outlined, title: l.noIncidents),
                item: (c, r) => Card(
                  child: ListTile(
                    key: Key('incident-${r.id}'),
                    leading: const Icon(Icons.report_outlined),
                    title: Text(
                      [
                        _incidentLabel(l, r.s('kind')),
                        if (r.s('event').isNotEmpty) eventLabel(l, r.s('event')),
                        _severityLabel(l, r.s('severity')),
                      ].join(' · '),
                      overflow: TextOverflow.ellipsis,
                    ),
                    subtitle: Text(
                      [r.s('date'), if (r.s('description').isNotEmpty) r.s('description')].join(' · '),
                      maxLines: 2,
                      overflow: TextOverflow.ellipsis,
                    ),
                    trailing: r.pending ? const Icon(Icons.cloud_upload_outlined) : const Icon(Icons.chevron_right),
                    // M13-B5: the incident page holds its weather days, claims and damage
                    onTap: r.pending ? null : () => context.push('/settings/records/incident/${r.id}'),
                  ),
                ),
              ),
              final t when _entities.containsKey(t) => EntityList(
                path: _entities[t]!.path,
                empty: EmptyState(icon: _entities[t]!.icon, title: l.nothingYet),
                item: (c, r) => Card(
                  child: ListTile(
                    key: Key('$t-${r.id}'),
                    leading: Icon(_entities[t]!.icon),
                    title: Text(_title(t, r), overflow: TextOverflow.ellipsis),
                    subtitle: Text(_subtitle(t, r), maxLines: 2, overflow: TextOverflow.ellipsis),
                    trailing: const Icon(Icons.chevron_right),
                    onTap: () => t == 'inspections'
                        ? context.push('/settings/records/inspection/${r.id}').then((_) => _refreshEntity(t))
                        : _edit(t, r),
                  ),
                ),
              ),
              _ => _List(
                path: '/v1/waste-records',
                empty: EmptyState(icon: Icons.recycling, title: l.noWaste),
                item: (c, r) => Card(
                  child: ListTile(
                    key: Key('waste-${r.id}'),
                    leading: Icon(r.json['flagged'] == true ? Icons.local_fire_department_outlined : Icons.recycling),
                    title: Text('${r.json['qty'] ?? ''} ${r.s('unit')}'),
                    subtitle: Text(
                      [r.s('date'), if (r.json['flagged'] == true) l.burningFlag].join(' · '),
                      maxLines: 2,
                      overflow: TextOverflow.ellipsis,
                    ),
                    trailing: r.pending ? const Icon(Icons.cloud_upload_outlined) : null,
                  ),
                ),
              ),
            },
        ],
      ),
    );
  }

  RecordSpecs get _specs =>
      RecordSpecs(ref, AppLocalizations.of(context), Localizations.localeOf(context).languageCode);

  String _title(String t, ApiRow r) {
    final l = AppLocalizations.of(context);
    return switch (t) {
      'certs' => [r.s('body'), r.s('number')].where((s) => s.isNotEmpty).join(' · ').ifEmpty(l.certification),
      'inspections' => '${r.s('date')} · ${r.s('authority')}'.trim(),
      'risks' => r.s('description'),
      'ecology' => '${_specs.ecologyLabel(r.s('kind'))}${r.s('count').isEmpty ? '' : ' · ${r.s('count')}'}',
      'training' => '${r.s('person_name')} · ${r.s('knowledge_title')}',
      _ => r.s('user_name').ifEmpty(r.s('role_name')),
    };
  }

  String _subtitle(String t, ApiRow r) {
    final l = AppLocalizations.of(context);
    return switch (t) {
      'certs' => [
        if (r.s('valid_to').isNotEmpty) l.validUntil(r.s('valid_to')),
        if (r.s('scope').isNotEmpty) r.s('scope'),
      ].join(' · '),
      'inspections' => [
        r.json['closed'] == true ? l.closedLabel : l.openLabel,
        if ((r.json['corrective_open'] as num? ?? 0) > 0) l.correctiveOpen((r.json['corrective_open'] as num).toInt()),
      ].join(' · '),
      'risks' => [
        if (r.json['score'] != null) l.riskScore('${r.json['score']}'),
        if (r.s('review_on').isNotEmpty) l.reviewOnDate(r.s('review_on')),
      ].join(' · '),
      'ecology' => r.s('date'),
      'training' => [r.s('date'), if (r.s('trainer').isNotEmpty) r.s('trainer')].join(' · '),
      _ => (r.json['backup_names'] as List? ?? const []).join(', '),
    };
  }

  Future<void> _refreshEntity(String t) => ref.read(entityListProvider(_entities[t]!.path).notifier).refresh();

  Future<void> _edit(String t, ApiRow? r) async {
    final l = AppLocalizations.of(context);
    final e = _entities[t]!;
    final sp = _specs;
    final ok = await editEntity(
      context,
      ref,
      base: e.path,
      title: r == null ? l.add : l.edit,
      row: r,
      fields: switch (t) {
        'certs' => sp.certification(),
        'inspections' => sp.inspection(),
        'risks' => sp.risk(),
        'ecology' => sp.ecology(),
        'training' => sp.training(),
        _ => sp.coverPlan(),
      },
      canDelete: ref.read(canProvider('${e.module}.delete')),
      keyPrefix: t,
      offline: true,
    );
    if (ok) await _refreshEntity(t);
  }

  Future<bool?> _dialog(String title, Widget Function(void Function(void Function())) content, String saveKey) {
    final l = AppLocalizations.of(context);
    return showDialog<bool>(
      context: context,
      builder: (dc) => StatefulBuilder(
        builder: (dc, set) => AlertDialog(
          title: Text(title),
          scrollable: true,
          content: content(set),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
            FilledButton(key: Key(saveKey), onPressed: () => Navigator.of(dc).pop(true), child: Text(l.save)),
          ],
        ),
      ),
    );
  }

  Widget _dropdown<T>(String key, String label, T value, List<(T, String)> items, void Function(T) onChanged) =>
      DropdownButtonFormField<T>(
        key: Key(key),
        initialValue: value,
        isExpanded: true,
        decoration: InputDecoration(labelText: label),
        items: [
          for (final (v, text) in items)
            DropdownMenuItem(
              value: v,
              child: Text(text, overflow: TextOverflow.ellipsis),
            ),
        ],
        onChanged: (v) {
          if (v != null) onChanged(v);
        },
      );

  Future<void> _refresh(String path) => ref.read(recordListProvider(path).notifier).refresh();

  Future<void> _markAway() async {
    final l = AppLocalizations.of(context);
    final repo = ref.read(recordsRepositoryProvider);
    List<RecordOption> people;
    try {
      people = await repo.members();
    } catch (e) {
      if (mounted) _snack(context, ApiException.from(e).message);
      return;
    }
    if (!mounted || people.isEmpty) return;
    var who = people.first.id;
    final now = DateTime.now();
    var range = DateTimeRange(start: now, end: now);
    final ok = await _dialog(
      l.markAway,
      (set) => Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          _dropdown('away-person', l.person, who, [for (final p in people) (p.id, p.label)], (v) => set(() => who = v)),
          ListTile(
            key: const Key('away-dates'),
            contentPadding: EdgeInsets.zero,
            title: Text(l.awayDates),
            subtitle: Text('${_ymd(range.start)} – ${_ymd(range.end)}'),
            trailing: const Icon(Icons.date_range_outlined),
            onTap: () async {
              final r = await showDateRangePicker(
                context: context,
                firstDate: now.subtract(const Duration(days: 30)),
                lastDate: now.add(const Duration(days: 365)),
                initialDateRange: range,
                helpText: l.pickDates,
              );
              if (r != null) set(() => range = r);
            },
          ),
        ],
      ),
      'away-save',
    );
    if (ok != true || !mounted) return;
    try {
      final a = await repo.markAway(who, _ymd(range.start), _ymd(range.end));
      if (!mounted) return;
      final cover = a['cover_name'] as String?;
      _snack(context, cover == null ? l.noCoverFree : l.tasksMoved((a['reassigned'] as num? ?? 0).toInt(), cover));
    } catch (e) {
      if (mounted) _snack(context, ApiException.from(e).message);
    }
    await _refresh('/v1/absences');
  }

  Future<void> _addSop() async {
    final l = AppLocalizations.of(context);
    final title = TextEditingController(), body = TextEditingController();
    var kind = 'sop';
    final ok = await _dialog(
      l.addSop,
      (set) => Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          _dropdown('sop-kind', l.kSop, kind, [
            for (final k in _knowledgeKinds) (k, _kindLabel(l, k)),
          ], (v) => set(() => kind = v)),
          TextField(
            key: const Key('sop-title'),
            controller: title,
            decoration: InputDecoration(labelText: l.titleLabel),
          ),
          TextField(
            key: const Key('sop-body'),
            controller: body,
            minLines: 3,
            maxLines: 8,
            decoration: InputDecoration(labelText: l.steps),
          ),
        ],
      ),
      'sop-save',
    );
    if (ok != true || !mounted || title.text.trim().isEmpty) return;
    try {
      final sent = await ref.read(recordsRepositoryProvider).addKnowledge(kind, title.text.trim(), body.text.trim());
      if (!sent && mounted) showSavedOffline(context);
    } catch (e) {
      if (mounted) _snack(context, ApiException.from(e).message);
    }
    await _refresh('/v1/knowledge');
  }

  Future<void> _read(RecordRow r) => showDialog<void>(
    context: context,
    builder: (dc) => AlertDialog(
      title: Text(r.s('title')),
      scrollable: true,
      content: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: [
          SelectableText(r.s('body')),
          if ((r.json['doc_ids'] as List? ?? const []).isNotEmpty) ...[
            const SizedBox(height: Tokens.sm),
            Text(
              AppLocalizations.of(dc).linkedDocCount((r.json['doc_ids'] as List).length),
              key: const Key('sop-docs'),
              style: Theme.of(dc).textTheme.bodySmall,
            ),
          ],
        ],
      ),
      actions: [
        if (!r.pending && ref.read(canProvider('knowledge.edit')))
          TextButton(
            key: const Key('sop-edit'),
            onPressed: () async {
              Navigator.of(dc).pop();
              final l = AppLocalizations.of(context);
              final ok = await editEntity(
                context,
                ref,
                base: '/v1/knowledge',
                title: l.edit,
                row: ApiRow(r.json),
                fields: _specs.knowledge(),
                canDelete: ref.read(canProvider('knowledge.delete')),
                keyPrefix: 'sop',
                offline: true,
              );
              if (ok) await _refresh('/v1/knowledge');
            },
            child: Text(AppLocalizations.of(dc).edit),
          ),
        TextButton(onPressed: () => Navigator.of(dc).pop(), child: Text(MaterialLocalizations.of(dc).closeButtonLabel)),
      ],
    ),
  );

  Future<void> _reportIncident() async {
    final l = AppLocalizations.of(context);
    final desc = TextEditingController();
    var kind = 'accident', severity = 'low', event = '';
    final ok = await _dialog(
      l.reportIncident,
      (set) => Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          _dropdown('incident-kind', l.whatHappened, kind, [
            for (final k in _incidentKinds) (k, _incidentLabel(l, k)),
          ], (v) => set(() => kind = v)),
          if (kind == 'weather' || kind == 'flood')
            _dropdown('incident-event', l.dmg_event, event, [
              ('', '—'),
              for (final k in weatherEvents) (k, eventLabel(l, k)),
            ], (v) => set(() => event = v)),
          _dropdown('incident-severity', l.severity, severity, [
            for (final k in _severities) (k, _severityLabel(l, k)),
          ], (v) => set(() => severity = v)),
          TextField(
            key: const Key('incident-desc'),
            controller: desc,
            minLines: 2,
            maxLines: 5,
            decoration: InputDecoration(labelText: l.description, helperText: l.noMedicalDetails, helperMaxLines: 2),
          ),
        ],
      ),
      'incident-save',
    );
    if (ok != true || !mounted) return;
    await _saveOffline('/v1/incidents', {
      'kind': kind,
      'severity': severity,
      'description': desc.text.trim(),
      'date': _ymd(DateTime.now()),
      if ((kind == 'weather' || kind == 'flood') && event.isNotEmpty) ...{'event': event, 'start_on': _ymd(DateTime.now())},
    });
  }

  /// Records a suggested weather incident as-is (the user can edit it later).
  Future<void> _recordSuggestion(Map<String, dynamic> x) async {
    final l = AppLocalizations.of(context);
    await _saveOffline('/v1/incidents', {
      'farm_id': x['farm_id'],
      'date': x['date'],
      'kind': x['kind'],
      'severity': x['severity'],
      'description': weatherSummary(l, x),
      'event': ?eventFromReasons(x['reasons'] as List?),
      'start_on': x['date'],
    });
    ref.invalidate(_suggestionsProvider);
  }

  Future<void> _recordWaste() async {
    final l = AppLocalizations.of(context);
    final repo = ref.read(recordsRepositoryProvider);
    final lang = Localizations.localeOf(context).languageCode;
    List<RecordOption> streams, methods;
    try {
      streams = await repo.lookups('waste_stream', lang);
      methods = await repo.lookups('waste_method', lang);
    } catch (e) {
      if (mounted) _snack(context, ApiException.from(e).message);
      return;
    }
    if (!mounted || streams.isEmpty || methods.isEmpty) return;
    var stream = streams.first.id, method = methods.first.id, unit = 'kg';
    final qty = TextEditingController();
    final ok = await _dialog(
      l.recordWaste,
      (set) => Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          _dropdown('waste-stream', l.wasteType, stream, [
            for (final o in streams) (o.id, o.label),
          ], (v) => set(() => stream = v)),
          TextField(
            key: const Key('waste-qty'),
            controller: qty,
            keyboardType: const TextInputType.numberWithOptions(decimal: true),
            decoration: InputDecoration(labelText: l.quantity),
          ),
          _dropdown('waste-unit', l.unit, unit, [for (final u in _wasteUnits) (u, u)], (v) => set(() => unit = v)),
          _dropdown('waste-method', l.handledBy, method, [
            for (final o in methods) (o.id, o.label),
          ], (v) => set(() => method = v)),
        ],
      ),
      'waste-save',
    );
    final n = num.tryParse(qty.text.trim().replaceAll(',', '.'));
    if (ok != true || !mounted || n == null || n < 0) return;
    await _saveOffline('/v1/waste-records', {
      'stream': stream,
      'qty': n,
      'unit': unit,
      'method': method,
      'date': _ymd(DateTime.now()),
    });
  }

  Future<void> _saveOffline(String path, Map<String, dynamic> body) async {
    final l = AppLocalizations.of(context);
    try {
      final online = await ref.read(recordsRepositoryProvider).addOffline(path, body);
      if (!online && mounted) _snack(context, l.savedOffline);
    } catch (e) {
      if (mounted) _snack(context, ApiException.from(e).message);
    }
    await _refresh(path);
  }
}

class _Entity {
  const _Entity(this.path, this.module, this.icon);
  final String path, module;
  final IconData icon;
}

const _entities = {
  'certs': _Entity('/v1/certifications', 'compliance', Icons.verified_outlined),
  'inspections': _Entity('/v1/inspections', 'compliance', Icons.fact_check_outlined),
  'risks': _Entity('/v1/risks', 'risks', Icons.warning_amber_outlined),
  'ecology': _Entity('/v1/ecology-records', 'ecology', Icons.emoji_nature_outlined),
  'training': _Entity('/v1/training-records', 'knowledge', Icons.school_outlined),
  'cover': _Entity('/v1/cover-plans', 'cover', Icons.people_alt_outlined),
};

extension on String {
  String ifEmpty(String other) => isEmpty ? other : this;
}

/// "Heavy rain 120 mm · strong wind 18 m/s" from a suggestion's reasons and readings.
String weatherSummary(AppLocalizations l, Map<String, dynamic> x) {
  String n(Object? v) => v is num ? (v == v.roundToDouble() ? '${v.toInt()}' : v.toStringAsFixed(1)) : '';
  return [
    for (final r in (x['reasons'] as List? ?? const []))
      switch (r) {
        'heavy_rain' => l.wxHeavyRain(n(x['rain_mm'])),
        'gale' => l.wxGale(n(x['wind'])),
        'heat' => l.wxHeat(n(x['tmax'])),
        _ => l.wxFrost(n(x['tmin'])),
      },
  ].join(' · ');
}

final _suggestionsProvider = FutureProvider.autoDispose<List<Map<String, dynamic>>>(
  (ref) => ref.read(recordsRepositoryProvider).incidentSuggestions(),
);

/// Weather events worth an incident (TODO 29): shown above the incident list, one tap records them.
class _WeatherSuggestions extends ConsumerWidget {
  const _WeatherSuggestions({required this.onRecord});
  final Future<void> Function(Map<String, dynamic>) onRecord;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final items = ref.watch(_suggestionsProvider).value ?? const [];
    if (items.isEmpty) return const SizedBox.shrink();
    return Card(
      key: const Key('weather-suggestions'),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          ListTile(leading: const Icon(Icons.thunderstorm_outlined), title: Text(l.weatherSuggestionsTitle)),
          for (final x in items.take(5))
            ListTile(
              key: Key('weather-suggestion-${x['farm_id']}-${x['date']}'),
              title: Text('${x['farm_name'] ?? ''} · ${x['date'] ?? ''}', overflow: TextOverflow.ellipsis),
              subtitle: Text(weatherSummary(l, x)),
              trailing: TextButton(onPressed: () => onRecord(x), child: Text(l.recordIt)),
            ),
        ],
      ),
    );
  }
}

class _List extends ConsumerWidget {
  const _List({required this.path, required this.empty, required this.item, this.header});
  final String path;
  final Widget empty;
  final Widget? header;
  final Widget Function(BuildContext, RecordRow) item;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final state = ref.watch(recordListProvider(path));
    final ctrl = ref.read(recordListProvider(path).notifier);
    return ContentWidth(
      child: PagedListView<RecordRow>(
        state: state,
        onRefresh: ctrl.refresh,
        onLoadMore: ctrl.loadMore,
        header: header,
        empty: empty,
        itemBuilder: item,
      ),
    );
  }
}
