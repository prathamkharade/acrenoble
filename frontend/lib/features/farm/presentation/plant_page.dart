import 'dart:math' as math;

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart' show ContentWidth, EmptyState;
import '../../work/presentation/work_labels.dart';
import '../data/farm_repository.dart';

/// Everything the plant page shows, loaded together.
class PlantPageData {
  const PlantPageData(this.plant, this.page, this.yoy);
  final Map<String, dynamic> plant, page;
  final Map<String, dynamic>? yoy; // null without reports.view

  List<Map<String, dynamic>> list(Map<String, dynamic> j, String k) => [
    for (final x in (j[k] as List? ?? const [])) (x as Map).cast<String, dynamic>(),
  ];

  List<Map<String, dynamic>> get timeline => list(page, 'timeline');
  List<Map<String, dynamic>> get seasons => list(page, 'seasons');

  /// (year, kg or null) for the last five years.
  List<(int, double?)> get years => [
    for (final y in list(yoy ?? const {}, 'years'))
      (
        (y['year'] as num).toInt(),
        ((y['metrics'] as List? ?? const [])
                    .cast<Map<dynamic, dynamic>>()
                    .where((m) => m['key'] == 'yield_kg')
                    .firstOrNull?['value']
                as num?)
            ?.toDouble(),
      ),
  ];
}

final plantPageProvider = FutureProvider.autoDispose.family<PlantPageData, String>((ref, id) async {
  final repo = ref.read(farmRepositoryProvider);
  final canYoY = ref.read(canProvider('reports.view'));
  final r = await Future.wait([repo.plant(id), repo.plantPage(id), if (canYoY) repo.plantYoY(id)]);
  return PlantPageData(r[0], r[1], canYoY ? r[2] : null);
});

/// Plant page (TODO 14/28): details, yield by season, year-on-year yield and a timeline of work,
/// scouting, growth stages and harvest on this plant.
class PlantPage extends ConsumerWidget {
  const PlantPage({super.key, required this.plantId, this.code});
  final String plantId;
  final String? code;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final async = ref.watch(plantPageProvider(plantId));
    return Scaffold(
      appBar: AppBar(title: Text(code ?? l.plant)),
      body: ContentWidth(
        child: async.when(
          loading: () => const Center(child: CircularProgressIndicator()),
          error: (e, _) => EmptyState(icon: Icons.cloud_off_outlined, title: ApiException.from(e).message),
          data: (d) => RefreshIndicator(
            onRefresh: () => ref.refresh(plantPageProvider(plantId).future),
            child: ListView(
              key: const Key('plant-list'),
              padding: const EdgeInsets.all(Tokens.md),
              children: [
                _Details(plant: d.plant),
                if (d.seasons.isNotEmpty) ...[
                  _Heading(l.yieldBySeason),
                  _Bars(
                    key: const Key('plant-seasons'),
                    rows: [for (final s in d.seasons) (s['season'] as String, (s['kg'] as num?)?.toDouble())],
                  ),
                ],
                if (d.yoy != null && d.years.any((y) => y.$2 != null)) ...[
                  _Heading(l.yieldYearOnYear),
                  _Bars(key: const Key('plant-yoy'), rows: [for (final (y, kg) in d.years) ('$y', kg)]),
                ],
                _Heading(l.timeline),
                if (d.timeline.isEmpty) EmptyState(icon: Icons.history, title: l.nothingRecordedYet),
                for (final e in d.timeline) _Event(e: e),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

class _Heading extends StatelessWidget {
  const _Heading(this.text);
  final String text;
  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.only(top: Tokens.md, bottom: Tokens.sm),
    child: Text(text, style: Theme.of(context).textTheme.titleMedium),
  );
}

class _Details extends StatelessWidget {
  const _Details({required this.plant});
  final Map<String, dynamic> plant;

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    String s(String k) => '${plant[k] ?? ''}';
    final parts = [
      if (s('status').isNotEmpty) s('status'),
      if (s('planted_on').isNotEmpty) l.plantedOn(s('planted_on')),
      if (plant['health'] != null) l.healthLevel((plant['health'] as num).toInt()),
    ];
    return Card(
      child: ListTile(
        leading: const Icon(Icons.park_outlined),
        title: Text(s('code').isEmpty ? l.plant : s('code')),
        subtitle: parts.isEmpty ? null : Text(parts.join(' · ')),
      ),
    );
  }
}

/// Horizontal bars with the number written next to each (never length alone).
class _Bars extends StatelessWidget {
  const _Bars({super.key, required this.rows});
  final List<(String, double?)> rows;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final max = rows.fold<double>(0, (m, r) => math.max(m, r.$2 ?? 0));
    return Column(
      children: [
        for (final (label, v) in rows)
          Padding(
            padding: const EdgeInsets.symmetric(vertical: Tokens.xs),
            child: Row(
              children: [
                SizedBox(width: 96, child: Text(label, overflow: TextOverflow.ellipsis)),
                Expanded(
                  child: LinearProgressIndicator(
                    value: max <= 0 || v == null ? 0 : v / max,
                    minHeight: 12,
                    color: scheme.primary,
                    backgroundColor: scheme.surfaceContainerHighest,
                  ),
                ),
                SizedBox(
                  width: 80,
                  child: Text(v == null ? '—' : '${v.toStringAsFixed(v < 10 ? 1 : 0)} kg', textAlign: TextAlign.end),
                ),
              ],
            ),
          ),
      ],
    );
  }
}

class _Event extends StatelessWidget {
  const _Event({required this.e});
  final Map<String, dynamic> e;

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final at = '${e['at'] ?? ''}';
    final date = at.length >= 10 ? at.substring(0, 10) : at;
    final (icon, title, sub) = switch (e['kind']) {
      'activity' => (
        Icons.task_alt_outlined,
        (e['title'] as String?)?.isNotEmpty == true ? e['title'] as String : l.task,
        statusLabel(l, '${e['status']}'),
      ),
      'observation' => (
        Icons.bug_report_outlined,
        kindLabel(l, '${e['obs_kind']}'),
        '${l.severity}: ${e['severity'] ?? '—'}',
      ),
      'stage' => (Icons.timeline, l.growthStage, e['condition'] == null ? '' : '${l.condition}: ${e['condition']}'),
      _ => (Icons.agriculture_outlined, l.harvestLot('${e['code'] ?? ''}'), '${e['qty'] ?? ''} ${e['unit'] ?? ''}'),
    };
    return Card(
      child: ListTile(
        key: Key('plant-event-${e['id']}'),
        leading: Icon(icon),
        title: Text(title, overflow: TextOverflow.ellipsis),
        subtitle: Text([date, if (sub.isNotEmpty) sub].join(' · ')),
      ),
    );
  }
}
