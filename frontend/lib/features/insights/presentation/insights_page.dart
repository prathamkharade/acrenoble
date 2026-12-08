import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../application/insights_controllers.dart';
import '../data/insights_repository.dart';
import 'months_view.dart';

String _fmt(Object? n) {
  if (n is! num) return '–';
  return n == n.roundToDouble() ? n.toInt().toString() : n.toStringAsFixed(n.abs() < 100 ? 2 : 0);
}

void _snack(BuildContext context, Object e) =>
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));

/// More → Insights: this year's crops (harvest, yield/acre, cost/kg, price/kg, profit, each with the reason
/// when it cannot be worked out), the alerts inbox and global search.
class InsightsPage extends ConsumerStatefulWidget {
  const InsightsPage({super.key});

  @override
  ConsumerState<InsightsPage> createState() => _InsightsPageState();
}

class _InsightsPageState extends ConsumerState<InsightsPage> with TickerProviderStateMixin {
  TabController? _tc;
  List<String> _tabs = const [];

  @override
  void dispose() {
    _tc?.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final reports = ref.watch(canProvider('reports.view'));
    final tabs = [if (reports) 'crops', if (reports) 'months', if (ref.watch(canProvider('alerts.view'))) 'alerts'];
    if (tabs.join() != _tabs.join()) {
      _tc?.dispose();
      _tc = TabController(length: tabs.length, vsync: this);
      _tabs = tabs;
    }
    return Scaffold(
      appBar: AppBar(
        title: Text(l.insights),
        actions: [
          IconButton(
            key: const Key('insights-search'),
            tooltip: l.search,
            icon: const Icon(Icons.search),
            onPressed: () => showSearch(context: context, delegate: _Search(ref, l)),
          ),
          if (reports)
            IconButton(
              key: const Key('insights-recompute'),
              tooltip: l.recomputeNow,
              icon: const Icon(Icons.refresh),
              onPressed: () => ref.read(insightsSummaryProvider.notifier).recompute(),
            ),
        ],
        bottom: TabBar(
          controller: _tc,
          tabs: [
            for (final t in tabs)
              Tab(
                text: switch (t) {
                  'crops' => l.cropResults,
                  'months' => l.monthsTab,
                  _ => l.alerts,
                },
              ),
          ],
        ),
      ),
      body: TabBarView(
        controller: _tc,
        children: [
          for (final t in tabs)
            switch (t) {
              'crops' => const _Crops(),
              'months' => const MonthsView(),
              _ => const _Alerts(),
            },
        ],
      ),
    );
  }
}

class _Crops extends ConsumerWidget {
  const _Crops();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final async = ref.watch(insightsSummaryProvider);
    return async.when(
      loading: () => const Center(child: CircularProgressIndicator()),
      error: (e, _) =>
          ErrorState(message: ApiException.from(e).message, onRetry: () => ref.invalidate(insightsSummaryProvider)),
      data: (items) => items.isEmpty
          ? EmptyState(icon: Icons.insights_outlined, title: l.noInsights)
          : RefreshIndicator(
              onRefresh: () => ref.read(insightsSummaryProvider.notifier).recompute(),
              child: ContentWidth(
                child: ListView.builder(
                  padding: const EdgeInsets.all(Tokens.sm),
                  itemCount: items.length,
                  itemBuilder: (c, i) => _BatchCard(items[i]),
                ),
              ),
            ),
    );
  }
}

class _BatchCard extends StatelessWidget {
  const _BatchCard(this.b);
  final Map<String, dynamic> b;

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final t = Theme.of(context);
    final metrics = (b['metrics'] as Map?)?.cast<String, dynamic>() ?? const {};
    final shown = <(String, String, String)>[
      ('yield_kg', l.harvestKg, 'kg'),
      ('yield_per_acre', l.yieldPerAcre, 'kg'),
      ('cost_per_kg', l.costPerKg, ''),
      ('revenue_per_kg', l.revenuePerKg, ''),
      ('profit', l.profit, ''),
    ].where((s) => metrics.containsKey(s.$1)).toList();
    // each reason once, even when several metrics share it (e.g. area missing)
    final reasons = <String, String>{};
    double? partial;
    for (final s in shown) {
      final m = (metrics[s.$1] as Map).cast<String, dynamic>();
      for (final r in (m['missing'] as List? ?? const []).cast<Map<String, dynamic>>()) {
        reasons['${r['code']}:${r['id']}'] = r['label'] as String? ?? '${r['code']}';
      }
      final comp = (m['completeness'] as num?)?.toDouble();
      if (m['value'] != null && comp != null && comp < 1) partial = comp;
    }
    return Card(
      key: Key('batch-${b['name']}'),
      child: Padding(
        padding: const EdgeInsets.all(Tokens.md),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(b['name'] as String? ?? '', style: t.textTheme.titleMedium, overflow: TextOverflow.ellipsis),
            Text(b['crop'] as String? ?? '', style: t.textTheme.bodyMedium),
            const SizedBox(height: Tokens.sm),
            if (metrics.isEmpty) Text(l.notComputedYet),
            Wrap(
              spacing: Tokens.md,
              runSpacing: Tokens.sm,
              children: [
                for (final s in shown)
                  Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Text(s.$2, style: t.textTheme.labelMedium),
                      Text(
                        '${_fmt((metrics[s.$1] as Map)['value'])}${s.$3.isEmpty ? '' : ' ${s.$3}'}',
                        key: Key('metric-${s.$1}'),
                        style: t.textTheme.titleMedium,
                      ),
                    ],
                  ),
              ],
            ),
            if (partial != null)
              Padding(
                padding: const EdgeInsets.only(top: Tokens.xs),
                child: Text(l.partialData((partial * 100).round().toString()), style: t.textTheme.bodySmall),
              ),
            for (final r in reasons.values)
              Padding(
                padding: const EdgeInsets.only(top: Tokens.xs),
                child: Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Icon(Icons.info_outline, size: 18, color: t.colorScheme.tertiary),
                    const SizedBox(width: Tokens.xs),
                    Expanded(child: Text(r, style: t.textTheme.bodyMedium)),
                  ],
                ),
              ),
          ],
        ),
      ),
    );
  }
}

class _Alerts extends ConsumerWidget {
  const _Alerts();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final canEdit = ref.watch(canProvider('alerts.edit'));
    return ref
        .watch(alertsProvider)
        .when(
          loading: () => const Center(child: CircularProgressIndicator()),
          error: (e, _) =>
              ErrorState(message: ApiException.from(e).message, onRetry: () => ref.invalidate(alertsProvider)),
          data: (items) => items.isEmpty
              ? EmptyState(icon: Icons.check_circle_outline, title: l.noAlerts)
              : ContentWidth(
                  child: ListView.builder(
                    padding: const EdgeInsets.all(Tokens.sm),
                    itemCount: items.length,
                    itemBuilder: (c, i) {
                      final a = items[i];
                      final scheme = Theme.of(c).colorScheme;
                      final color = switch (a['severity']) {
                        'high' => scheme.error,
                        'medium' => scheme.tertiary,
                        _ => scheme.outline,
                      };
                      Future<void> act(String s) async {
                        try {
                          await ref.read(alertsProvider.notifier).set(a, s);
                        } catch (e) {
                          if (c.mounted) _snack(c, e);
                        }
                      }

                      return Card(
                        child: ListTile(
                          key: Key('alert-${a['rule']}'),
                          leading: Icon(
                            a['status'] == 'ack' ? Icons.notifications_none : Icons.notifications_active,
                            color: color,
                          ),
                          title: Text(a['title'] as String? ?? '', maxLines: 2, overflow: TextOverflow.ellipsis),
                          // livestock alerts open the animal or group they are about (M12-B5)
                          onTap: switch ((a['entity'], a['entity_id'])) {
                            ('animals', final String id) => () => GoRouter.of(c).push('/livestock/animal/$id'),
                            ('animal_groups', final String id) => () => GoRouter.of(c).push('/livestock/group/$id'),
                            _ => null,
                          },
                          subtitle: a['status'] == 'ack' ? Text(l.acknowledge) : null,
                          trailing: canEdit
                              ? PopupMenuButton<String>(
                                  key: Key('alert-menu-${a['rule']}'),
                                  onSelected: act,
                                  itemBuilder: (_) => [
                                    if (a['status'] != 'ack') PopupMenuItem(value: 'ack', child: Text(l.acknowledge)),
                                    PopupMenuItem(value: 'resolved', child: Text(l.resolveAlert)),
                                    PopupMenuItem(value: 'muted', child: Text(l.muteAlert)),
                                  ],
                                )
                              : null,
                        ),
                      );
                    },
                  ),
                ),
        );
  }
}

class _Search extends SearchDelegate<void> {
  _Search(this.ref, AppLocalizations l) : super(searchFieldLabel: l.searchHint);
  final WidgetRef ref;

  static const _icons = {
    'farm': Icons.landscape_outlined,
    'field': Icons.grid_view,
    'plot': Icons.grid_on,
    'crop_batch': Icons.eco_outlined,
    'activity': Icons.task_alt,
    'lot': Icons.inventory_outlined,
    'item': Icons.inventory_2_outlined,
    'party': Icons.store_outlined,
    'person': Icons.person_outline,
    'asset': Icons.agriculture_outlined,
  };

  @override
  List<Widget> buildActions(BuildContext context) => [
    if (query.isNotEmpty) IconButton(icon: const Icon(Icons.clear), onPressed: () => query = ''),
  ];

  @override
  Widget buildLeading(BuildContext context) =>
      IconButton(icon: const BackButtonIcon(), onPressed: () => close(context, null));

  @override
  Widget buildSuggestions(BuildContext context) => buildResults(context);

  @override
  Widget buildResults(BuildContext context) {
    final l = AppLocalizations.of(context);
    final q = query.trim();
    if (q.length < 2) return const SizedBox.shrink();
    return FutureBuilder<List<Map<String, dynamic>>>(
      future: ref.read(insightsRepositoryProvider).search(q),
      builder: (c, s) {
        if (s.hasError) return Center(child: Text(ApiException.from(s.error!).message));
        if (!s.hasData) return const Center(child: CircularProgressIndicator());
        final items = s.data!;
        if (items.isEmpty) return EmptyState(icon: Icons.search_off, title: l.noResults);
        return ListView(
          children: [
            for (final it in items)
              ListTile(
                key: Key('search-${it['entity']}-${it['title']}'),
                leading: Icon(_icons[it['entity']] ?? Icons.label_outline),
                title: Text(it['title'] as String? ?? '', overflow: TextOverflow.ellipsis),
                subtitle: Text(it['subtitle'] as String? ?? '', overflow: TextOverflow.ellipsis),
                onTap: (it['path'] as String? ?? '').isEmpty
                    ? null
                    : () {
                        final path = it['path'] as String;
                        close(c, null);
                        GoRouter.of(c).go(path);
                      },
              ),
          ],
        );
      },
    );
  }
}
