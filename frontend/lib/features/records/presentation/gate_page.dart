import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/adaptive_fab.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../../shared/widgets/record_form.dart';

/// M13-B7 visitor register (More → Visitor register): quick check-in at the gate, "on site now" for emergencies
/// (overstays past closing time flagged), one-tap check-out, every visit. Check-in and check-out go through the
/// Outbox with a client id, so a gate without signal still records them once. No ID numbers or photos
/// (RULES §17 Visitors); visits are purged a year after check-in.

const visitsPath = '/v1/visits';
const onSitePath = '/v1/visits?filter[on_site]=true';

/// Biosecurity / safety checklist items (stored as `checklist {key: true}`); the biosecurity ones are asked
/// only on livestock farms.
const biosecurityChecks = ['footbath', 'clean_clothes', 'no_animal_contact_48h'];
const safetyChecks = ['safety_briefing'];

String checkLabel(AppLocalizations l, String k) => switch (k) {
  'footbath' => l.vis_chkFootbath,
  'clean_clothes' => l.vis_chkClothes,
  'no_animal_contact_48h' => l.vis_chkNoAnimals,
  _ => l.vis_chkBriefing,
};

class GatePage extends ConsumerStatefulWidget {
  const GatePage({super.key});

  @override
  ConsumerState<GatePage> createState() => _GatePageState();
}

class _GatePageState extends ConsumerState<GatePage> with SingleTickerProviderStateMixin {
  late final _tc = TabController(length: 2, vsync: this);

  @override
  void dispose() {
    _tc.dispose();
    super.dispose();
  }

  void _refresh() {
    ref.invalidate(entityListProvider(onSitePath));
    ref.invalidate(entityListProvider(visitsPath));
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return Scaffold(
      appBar: AppBar(
        title: Text(l.vis_title),
        bottom: TabBar(
          controller: _tc,
          tabs: [
            Tab(text: l.vis_onSite),
            Tab(text: l.vis_all),
          ],
        ),
      ),
      floatingActionButton: ref.watch(canProvider('visitors.create'))
          ? AdaptiveFab(
              key: const Key('gate-check-in'),
              onPressed: () async {
                if (await checkIn(context, ref)) _refresh();
              },
              icon: Icons.login,
              label: l.vis_checkIn,
            )
          : null,
      body: TabBarView(
        controller: _tc,
        children: [
          EntityList(
            key: const Key('gate-on-site'),
            path: onSitePath,
            empty: EmptyState(icon: Icons.door_front_door_outlined, title: l.vis_noneOnSite),
            item: (c, r) => VisitTile(r, onChanged: _refresh),
          ),
          EntityList(
            key: const Key('gate-all'),
            path: visitsPath,
            empty: EmptyState(icon: Icons.badge_outlined, title: l.vis_none),
            item: (c, r) => VisitTile(r, onChanged: _refresh),
          ),
        ],
      ),
    );
  }
}

String _hm(String iso) {
  final t = DateTime.tryParse(iso)?.toLocal();
  if (t == null) return '';
  String two(int n) => n.toString().padLeft(2, '0');
  return '${ymd(t)} ${two(t.hour)}:${two(t.minute)}';
}

class VisitTile extends ConsumerWidget {
  const VisitTile(this.r, {super.key, required this.onChanged});
  final ApiRow r;
  final VoidCallback onChanged;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final inside = r.json['out_at'] == null;
    final overstay = r.json['overstay'] == true;
    final count = r.json['people_count'] as int? ?? 1;
    final canEdit = ref.watch(canProvider('visitors.edit'));
    return Card(
      child: ListTile(
        key: Key('visit-${r.s('name')}'),
        leading: Icon(
          overstay ? Icons.warning_amber_outlined : (inside ? Icons.person_pin_circle_outlined : Icons.logout),
          color: overstay ? Theme.of(context).colorScheme.error : null,
        ),
        title: Text([r.s('name'), if (count > 1) '+${count - 1}'].join(' '), overflow: TextOverflow.ellipsis),
        subtitle: Text(
          [
            if (r.s('organisation').isNotEmpty) r.s('organisation'),
            r.s('farm_name'),
            l.vis_inAt(_hm(r.s('in_at'))),
            if (!inside) l.vis_outAt(_hm(r.s('out_at'))),
            if (r.s('vehicle_no').isNotEmpty) r.s('vehicle_no'),
            if (overstay) l.vis_overstay,
          ].join(' · '),
          maxLines: 3,
          overflow: TextOverflow.ellipsis,
        ),
        trailing: inside && canEdit
            ? TextButton(
                key: Key('check-out-${r.s('name')}'),
                onPressed: () async {
                  if (await checkOut(context, ref, r)) onChanged();
                },
                child: Text(l.vis_checkOut),
              )
            : null,
        onTap: canEdit
            ? () async {
                if (await editVisit(context, ref, r)) onChanged();
              }
            : null,
      ),
    );
  }
}

List<FieldSpec> visitFields(
  WidgetRef ref,
  AppLocalizations l,
  String lang, {
  required bool livestock,
  bool edit = false,
}) {
  final api = ref.read(entityApiProvider);
  return [
    FieldSpec('name', l.vis_name, FieldKind.text, required: true),
    FieldSpec(
      'purpose',
      l.vis_purpose,
      FieldKind.choice,
      required: true,
      load: () => api.lookups('visit_purpose', lang),
    ),
    FieldSpec(
      'farm_id',
      l.farm,
      FieldKind.ref,
      required: true,
      load: () => api.options('/v1/farms', (x) => x['name'] as String? ?? ''),
    ),
    FieldSpec('phone', l.vis_phone, FieldKind.text, helper: l.vis_phoneHelp),
    FieldSpec('organisation', l.vis_organisation, FieldKind.text),
    FieldSpec('host_user_id', l.vis_host, FieldKind.ref, load: api.members),
    FieldSpec('vehicle_no', l.vis_vehicle, FieldKind.text),
    FieldSpec('people_count', l.vis_people, FieldKind.integer, min: 1, max: 500),
    FieldSpec('material_in', l.vis_materialIn, FieldKind.text),
    if (edit) FieldSpec('material_out', l.vis_materialOut, FieldKind.text),
    for (final k in [if (livestock) ...biosecurityChecks, ...safetyChecks])
      FieldSpec('chk_$k', checkLabel(l, k), FieldKind.toggle),
    FieldSpec('ack', l.vis_ack, FieldKind.toggle, helper: l.vis_ackHelp),
    FieldSpec('notes', l.notesLabel, FieldKind.multiline),
  ];
}

/// Folds the form's `chk_*` toggles into `checklist` (keeping ticks the form did not show).
Map<String, dynamic> foldChecks(Map<String, dynamic> body, [Map<String, dynamic>? current]) {
  final out = <String, dynamic>{};
  Map<String, dynamic>? checks;
  for (final e in body.entries) {
    if (e.key.startsWith('chk_')) {
      checks ??= {...?current};
      checks[e.key.substring(4)] = e.value == true;
    } else {
      out[e.key] = e.value;
    }
  }
  if (checks != null) out['checklist'] = checks;
  return out;
}

String _lang(BuildContext context) => Localizations.localeOf(context).languageCode;

/// Check-in form → POST through the Outbox (client id). True when saved or queued.
Future<bool> checkIn(BuildContext context, WidgetRef ref) async {
  final l = AppLocalizations.of(context);
  final fields = visitFields(ref, l, _lang(context), livestock: ref.read(canProvider('livestock.view')));
  final body = await showRecordForm(context, title: l.vis_checkIn, fields: fields, keyPrefix: 'visit', creating: true);
  if (body == null || !context.mounted) return false;
  try {
    final res = await ref.read(entityApiProvider).createOffline(visitsPath, {
      ...foldChecks(body),
      'in_at': DateTime.now().toUtc().toIso8601String(),
      'device_time': DateTime.now().toUtc().toIso8601String(),
    });
    if (res == null && context.mounted) showSavedOffline(context);
    return true;
  } catch (e) {
    if (context.mounted) showError(context, ApiException.from(e).message);
    return false;
  }
}

/// Check-out now (Outbox PATCH with the row's version).
Future<bool> checkOut(BuildContext context, WidgetRef ref, ApiRow r) async {
  try {
    final res = await ref.read(entityApiProvider).send('PATCH', '$visitsPath/${r.id}', {
      'out_at': DateTime.now().toUtc().toIso8601String(),
      'version': r.version,
    });
    if (res == null && context.mounted) showSavedOffline(context);
    return true;
  } catch (e) {
    if (context.mounted) showError(context, ApiException.from(e).message);
    return false;
  }
}

/// Edit (material out, corrections) or delete a visit.
Future<bool> editVisit(BuildContext context, WidgetRef ref, ApiRow r) async {
  final l = AppLocalizations.of(context);
  final checks = (r.json['checklist'] as Map?)?.cast<String, dynamic>() ?? const {};
  final fields = visitFields(ref, l, _lang(context), livestock: ref.read(canProvider('livestock.view')), edit: true);
  final body = await showRecordForm(
    context,
    title: r.s('name'),
    fields: fields,
    initial: {...r.json, for (final e in checks.entries) 'chk_${e.key}': e.value},
    canDelete: ref.read(canProvider('visitors.delete')),
    keyPrefix: 'visit',
  );
  if (body == null || !context.mounted) return false;
  final api = ref.read(entityApiProvider);
  try {
    final Map<String, dynamic>? res;
    if (body['_delete'] == true) {
      res = await api.send('DELETE', '$visitsPath/${r.id}');
    } else {
      final b = foldChecks(body, checks);
      if (b.isEmpty) return false;
      res = await api.send('PATCH', '$visitsPath/${r.id}', {...b, 'version': r.version});
    }
    if (res == null && context.mounted) showSavedOffline(context);
    return true;
  } catch (e) {
    if (context.mounted) showError(context, ApiException.from(e).message);
    return false;
  }
}
