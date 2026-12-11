import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/mini_chart.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../../shared/widgets/record_form.dart';
import '../data/assets_repository.dart';
import 'asset_specs.dart';

/// (bucket, from, to): day = last 30 days, week = last 26 weeks, month = last 12 months.
(String, String, String) rollupRange(String bucket, DateTime today, {int yearsBack = 0}) {
  final to = DateTime(today.year - yearsBack, today.month, today.day);
  final from = switch (bucket) {
    'week' => to.subtract(const Duration(days: 7 * 26)),
    'month' => DateTime(to.year - 1, to.month + 1, 1),
    _ => to.subtract(const Duration(days: 29)),
  };
  return (bucket, ymd(from), ymd(to));
}

/// Chart points from a `/v1/meters/:id/rollup` answer: use per bucket (delta) for counters, avg with a min–max
/// band for levels.
List<ChartPoint> rollupPoints(Map<String, dynamic> r) {
  final cumulative = r['cumulative'] == true;
  return [
    for (final x in (r['items'] as List? ?? const []).cast<Map<String, dynamic>>())
      ChartPoint(
        x['bucket'] as String? ?? '',
        (cumulative ? x['delta'] : x['avg']) as num?,
        low: cumulative ? null : x['min'] as num?,
        high: cumulative ? null : x['max'] as num?,
      ),
  ];
}

/// Last year's points lined up under this year's buckets (same day/month a year earlier; weeks within ±3 days).
List<ChartPoint> alignLastYear(List<ChartPoint> cur, List<ChartPoint> prev) {
  final byDay = {for (final p in prev) p.label: p};
  return [
    for (final c in cur)
      () {
        final d = DateTime.tryParse(c.label);
        if (d == null) return ChartPoint(c.label, null);
        final back = DateTime(d.year - 1, d.month, d.day);
        for (var off = 0; off <= 3; off++) {
          for (final x in {back.add(Duration(days: off)), back.subtract(Duration(days: off))}) {
            final hit = byDay[ymd(x)];
            if (hit != null) return ChartPoint(c.label, hit.value);
          }
        }
        return ChartPoint(c.label, null);
      }(),
  ];
}

final _meterProvider = FutureProvider.autoDispose.family<Map<String, dynamic>, String>(
  (ref, id) => ref.read(entityApiProvider).get('/v1/meters/$id'),
);

/// (this period, same period last year) rollups.
final _rollupProvider = FutureProvider.autoDispose.family<(Map<String, dynamic>, Map<String, dynamic>?), (String, String)>((
  ref,
  k,
) async {
  final api = ref.read(entityApiProvider);
  final now = DateTime.now();
  final (b, f, t) = rollupRange(k.$2, now);
  final cur = await api.get('/v1/meters/${k.$1}/rollup', {'bucket': b, 'from': f, 'to': t});
  Map<String, dynamic>? prev;
  try {
    final (_, pf, pt) = rollupRange(k.$2, now, yearsBack: 1);
    prev = await api.get('/v1/meters/${k.$1}/rollup', {'bucket': b, 'from': pf, 'to': pt});
  } catch (_) {}
  return (cur, prev);
});

/// A meter or sensor metric (TODO 27/28/30): chart by day / week / month with last year's same period, total and
/// year-on-year change, recent readings, add a reading (offline) and edit (name, unit, alert bounds).
class MeterPage extends ConsumerStatefulWidget {
  const MeterPage({super.key, required this.meterId});
  final String meterId;

  @override
  ConsumerState<MeterPage> createState() => _MeterPageState();
}

class _MeterPageState extends ConsumerState<MeterPage> {
  var _bucket = 'day';

  String get _readings => '/v1/meters/${widget.meterId}/readings';

  Future<void> _reload() async {
    ref.invalidate(_meterProvider(widget.meterId));
    ref.invalidate(_rollupProvider((widget.meterId, _bucket)));
    await ref.read(entityListProvider(_readings).notifier).refresh();
  }

  Future<void> _addReading() async {
    final l = AppLocalizations.of(context);
    final body = await showRecordForm(
      context,
      title: l.addReading,
      fields: [FieldSpec('value', l.valueLabel, FieldKind.number, required: true, min: -1e12)],
      keyPrefix: 'reading',
    );
    final v = body?['value'] as num?;
    if (v == null || !mounted) return;
    try {
      final online = await ref.read(assetsRepositoryProvider).addReading(widget.meterId, v);
      if (!online && mounted) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.savedOffline)));
      }
    } catch (e) {
      if (mounted) showError(context, ApiException.from(e).message);
    }
    await _reload();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final m = ref.watch(_meterProvider(widget.meterId));
    final roll = ref.watch(_rollupProvider((widget.meterId, _bucket)));
    final x = m.value;
    final module = x == null ? '' : _module(x['kind'] as String? ?? '');
    final canEdit = x != null && x['device_id'] == null && ref.watch(canProvider('$module.edit'));
    final unit = x?['unit'] as String? ?? '';
    return Scaffold(
      appBar: AppBar(
        title: Text(x?['name'] as String? ?? l.meter, overflow: TextOverflow.ellipsis),
        actions: [
          if (canEdit)
            IconButton(
              key: const Key('meter-edit'),
              tooltip: l.edit,
              icon: const Icon(Icons.edit_outlined),
              onPressed: () async {
                final ok = await editEntity(
                  context,
                  ref,
                  base: '/v1/meters',
                  title: l.edit,
                  row: ApiRow(x),
                  fields: AssetSpecs(ref, l, Localizations.localeOf(context).languageCode).meter(),
                  canDelete: ref.read(canProvider('$module.delete')),
                  keyPrefix: 'meter',
                );
                if (!ok || !context.mounted) return;
                try {
                  await ref.read(entityApiProvider).get('/v1/meters/${widget.meterId}');
                  await _reload();
                } catch (_) {
                  if (context.mounted) Navigator.of(context).maybePop();
                }
              },
            ),
        ],
      ),
      floatingActionButton: x != null && x['device_id'] == null && ref.watch(canProvider('$module.create'))
          ? FloatingActionButton.extended(heroTag: null, 
              key: const Key('meter-add-reading'),
              onPressed: _addReading,
              icon: const Icon(Icons.add),
              label: Text(l.addReading),
            )
          : null,
      body: m.hasError
          ? EmptyState(icon: Icons.cloud_off_outlined, title: ApiException.from(m.error!).message)
          : EntityList(
              path: _readings,
              header: Card(
                child: Padding(
                  padding: const EdgeInsets.all(Tokens.md),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: [
                      SegmentedButton<String>(
                        key: const Key('meter-bucket'),
                        segments: [
                          ButtonSegment(value: 'day', label: Text(l.byDay)),
                          ButtonSegment(value: 'week', label: Text(l.byWeek)),
                          ButtonSegment(value: 'month', label: Text(l.byMonth)),
                        ],
                        selected: {_bucket},
                        onSelectionChanged: (s) => setState(() => _bucket = s.first),
                      ),
                      const SizedBox(height: Tokens.md),
                      roll.when(
                        loading: () => const SizedBox(height: 160, child: Center(child: CircularProgressIndicator())),
                        error: (e, _) => Text(ApiException.from(e).message),
                        data: (r) {
                          final pts = rollupPoints(r.$1);
                          final prev = r.$2 == null ? null : alignLastYear(pts, rollupPoints(r.$2!));
                          final total = r.$1['total'] as num? ?? 0;
                          final prevTotal = r.$2?['total'] as num?;
                          final cumulative = r.$1['cumulative'] == true;
                          final yoy = prevTotal != null && prevTotal != 0 && prev!.any((p) => p.value != null)
                              ? ((total - prevTotal) / prevTotal * 100).round()
                              : null;
                          if (pts.isEmpty) return Text(l.noReadingsYet, key: const Key('meter-no-data'));
                          return Column(
                            crossAxisAlignment: CrossAxisAlignment.stretch,
                            children: [
                              MiniChart(
                                key: const Key('meter-chart'),
                                points: pts,
                                compare: prev != null && prev.any((p) => p.value != null) ? prev : null,
                                bars: cumulative,
                                unit: unit,
                              ),
                              const SizedBox(height: Tokens.sm),
                              Wrap(
                                spacing: Tokens.md,
                                children: [
                                  if (cumulative) Text(l.totalUse('${MiniChart.fmt(total)} $unit')),
                                  if (yoy != null)
                                    Text(l.vsLastYear(yoy > 0 ? '+$yoy' : '$yoy'), key: const Key('meter-yoy')),
                                  if (x?['alert_min'] != null) Text(l.alertBelow(MiniChart.fmt(x!['alert_min'] as num))),
                                  if (x?['alert_max'] != null) Text(l.alertAbove(MiniChart.fmt(x!['alert_max'] as num))),
                                ],
                              ),
                              if (prev != null && prev.any((p) => p.value != null))
                                Text(l.lastYearOutline, style: Theme.of(context).textTheme.labelSmall),
                            ],
                          );
                        },
                      ),
                    ],
                  ),
                ),
              ),
              empty: Padding(padding: const EdgeInsets.all(Tokens.md), child: Text(l.noReadingsYet)),
              item: (c, r) => ListTile(
                dense: true,
                title: Text('${MiniChart.fmt(r.json['value'] as num?)} $unit'),
                subtitle: Text(_when(r.s('ts'))),
                trailing: Text(r.s('source'), style: Theme.of(c).textTheme.labelSmall),
              ),
            ),
    );
  }
}

String _module(String kind) => switch (kind) {
  'electricity' || 'fuel' || 'solar' || 'grid_export' || 'cold_store' || 'power' => 'energy',
  'rain' || 'air_temp' || 'humidity' || 'wind' || 'solar_radiation' || 'leaf_wetness' || 'co2' => 'weather',
  'machine_hours' => 'assets',
  'trunk_diameter' || 'pest_count' || 'door' || 'smoke' || 'actuator' => 'sensors',
  _ => 'water',
};

String _when(String iso) {
  final t = DateTime.tryParse(iso)?.toLocal();
  if (t == null) return iso;
  String two(int x) => x.toString().padLeft(2, '0');
  return '${ymd(t)} ${two(t.hour)}:${two(t.minute)}';
}
