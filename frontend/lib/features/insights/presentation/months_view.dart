import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/mini_chart.dart';
import '../../../shared/widgets/paged_list_view.dart';

/// (this year, last year) of `/v1/insights/months` (org monthly metric_facts; money keys hidden without see_money).
final _monthsProvider = FutureProvider.autoDispose<(Map<String, dynamic>, Map<String, dynamic>)>((ref) async {
  final api = ref.read(entityApiProvider);
  final y = DateTime.now().year;
  final cur = await api.get('/v1/insights/months', {'year': y});
  Map<String, dynamic> prev = const {};
  try {
    prev = await api.get('/v1/insights/months', {'year': y - 1});
  } catch (_) {}
  return (cur, prev);
});

/// Month → metric key → value, unit.
Map<String, Map<String, (num?, String)>> monthMetrics(Map<String, dynamic> r) => {
  for (final m in (r['items'] as List? ?? const []).cast<Map<String, dynamic>>())
    '${m['month']}'.length >= 7 ? '${m['month']}'.substring(5, 7) : '': {
      for (final e in ((m['metrics'] as Map?) ?? const {}).entries)
        '${e.key}': ((e.value as Map)['value'] as num?, '${(e.value as Map)['unit'] ?? ''}'),
    },
};

/// Insights → Months (TODO 28): one metric at a time by month this year, last year as an outline.
class MonthsView extends ConsumerStatefulWidget {
  const MonthsView({super.key});

  @override
  ConsumerState<MonthsView> createState() => _MonthsViewState();
}

class _MonthsViewState extends ConsumerState<MonthsView> {
  String? _key;

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return ref
        .watch(_monthsProvider)
        .when(
          loading: () => const Center(child: CircularProgressIndicator()),
          error: (e, _) => EmptyState(icon: Icons.cloud_off_outlined, title: ApiException.from(e).message),
          data: (r) {
            final cur = monthMetrics(r.$1), prev = monthMetrics(r.$2);
            final keys = {for (final m in cur.values) ...m.keys}.toList()..sort();
            if (keys.isEmpty) return EmptyState(icon: Icons.bar_chart_outlined, title: l.noMonthsYet);
            final key = keys.contains(_key) ? _key! : keys.first;
            final unit = cur.values.map((m) => m[key]?.$2).whereType<String>().firstOrNull ?? '';
            final months = [for (var i = 1; i <= 12; i++) i.toString().padLeft(2, '0')];
            final names = MaterialLocalizations.of(context);
            String label(String mm) => names.formatMonthYear(DateTime(2000, int.parse(mm))).split(' ').first;
            final pts = [for (final mm in months) ChartPoint(label(mm), cur[mm]?[key]?.$1)];
            final last = [for (final mm in months) ChartPoint(label(mm), prev[mm]?[key]?.$1)];
            num sum(List<ChartPoint> p) => p.fold<num>(0, (a, x) => a + (x.value ?? 0));
            return ContentWidth(
              child: ListView(
                padding: const EdgeInsets.all(Tokens.md),
                children: [
                  DropdownButtonFormField<String>(
                    key: const Key('months-metric'),
                    initialValue: key,
                    isExpanded: true,
                    decoration: InputDecoration(labelText: l.metricLabel),
                    items: [
                      for (final k in keys)
                        DropdownMenuItem(value: k, child: Text(k.replaceAll('_', ' '), overflow: TextOverflow.ellipsis)),
                    ],
                    onChanged: (v) => setState(() => _key = v),
                  ),
                  const SizedBox(height: Tokens.md),
                  MiniChart(
                    key: const Key('months-chart'),
                    points: pts,
                    compare: last.any((p) => p.value != null) ? last : null,
                    unit: unit,
                  ),
                  const SizedBox(height: Tokens.sm),
                  Text(
                    [
                      l.totalUse('${MiniChart.fmt(sum(pts))} $unit'),
                      if (last.any((p) => p.value != null)) l.lastYearTotal('${MiniChart.fmt(sum(last))} $unit'),
                    ].join(' · '),
                  ),
                  if (last.any((p) => p.value != null))
                    Text(l.lastYearOutline, style: Theme.of(context).textTheme.labelSmall),
                ],
              ),
            );
          },
        );
  }
}
