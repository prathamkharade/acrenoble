import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/pagination/paged.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/adaptive_fab.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../../shared/widgets/record_form.dart';
import '../../work/application/work_controllers.dart';
import '../../work/data/work_repository.dart';
import 'feed.dart';
import 'livestock_specs.dart';

/// Animals tab (M12-B1): animals on the farm (or those that left) and the herds / flocks they are kept in.
class LivestockPage extends ConsumerStatefulWidget {
  const LivestockPage({super.key});
  @override
  ConsumerState<LivestockPage> createState() => _LivestockPageState();
}

class _LivestockPageState extends ConsumerState<LivestockPage> with TickerProviderStateMixin {
  late final TabController _tc = TabController(length: 4, vsync: this)..addListener(() => setState(() {}));

  @override
  void dispose() {
    _tc.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final canCreate = ref.watch(canProvider('livestock.create'));
    final forms = LivestockForms(ref, context);
    return Scaffold(
      appBar: AppBar(
        title: Text(l.animals),
        bottom: TabBar(
          controller: _tc,
          isScrollable: true,
          tabAlignment: TabAlignment.start,
          tabs: [
            Tab(key: const Key('tab-animals'), text: l.animals),
            Tab(key: const Key('tab-groups'), text: l.animalGroups),
            Tab(key: const Key('tab-due'), text: l.dueTab),
            Tab(key: const Key('tab-pastures'), text: l.pasturesTab),
          ],
        ),
      ),
      floatingActionButton: !canCreate || _tc.index >= 2
          ? null
          : _tc.index == 0
          ? AdaptiveFab(
              key: const Key('livestock-add-animal'),
              onPressed: forms.addAnimal,
              icon: Icons.add,
              label: l.addAnimal,
            )
          : AdaptiveFab(
              key: const Key('livestock-add-group'),
              onPressed: forms.addGroup,
              icon: Icons.add,
              label: l.addGroup,
            ),
      body: TabBarView(
        controller: _tc,
        children: [
          _List(
            table: 'animals',
            filters: _AnimalFilter(onChanged: (left) => _filterAnimals(left)),
            empty: EmptyState(icon: Icons.pets_outlined, title: l.noAnimals, message: l.noAnimalsBody),
            item: (c, r) => AnimalTile(row: r),
          ),
          _List(
            table: 'animal_groups',
            empty: EmptyState(icon: Icons.groups_outlined, title: l.noGroups, message: l.noGroupsBody),
            item: (c, r) => Card(
              child: ListTile(
                key: Key('group-${r.id}'),
                leading: Icon(r.kind == 'flock' ? Icons.egg_outlined : Icons.groups_outlined),
                title: Text(r.title),
                subtitle: Text(
                  [
                    groupKindLabel(l, r.kind ?? 'herd'),
                    if (r.json['head_count'] != null) l.headCountValue((r.json['head_count'] as num).toInt()),
                    if (r.pending) l.waitingToSync,
                  ].join(' · '),
                ),
                onTap: r.pending ? null : () => c.push('/livestock/group/${r.id}'),
              ),
            ),
          ),
          const DueList(),
          const PastureList(),
        ],
      ),
    );
  }

  void _filterAnimals(bool left) {
    final ctrl = ref.read(workListProvider('animals').notifier);
    final q = ref.read(workListProvider('animals')).query;
    ctrl.setQuery(q.copyWith(filters: {'status][in': left ? exitStatuses.join(',') : 'active,dry,pregnant,missing'}));
  }
}

/// On the farm / left the farm.
class _AnimalFilter extends ConsumerWidget {
  const _AnimalFilter({required this.onChanged});
  final void Function(bool left) onChanged;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final left = (ref.watch(workListProvider('animals')).query.filters['status][in'] ?? '').startsWith('sold');
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: Tokens.sm),
      child: Wrap(
        spacing: Tokens.sm,
        children: [
          ChoiceChip(
            key: const Key('animals-on-farm'),
            label: Text(l.animalActive),
            selected: !left,
            onSelected: (_) => onChanged(false),
          ),
          ChoiceChip(
            key: const Key('animals-left'),
            label: Text(l.animalsLeft),
            selected: left,
            onSelected: (_) => onChanged(true),
          ),
        ],
      ),
    );
  }
}

class AnimalTile extends StatelessWidget {
  const AnimalTile({super.key, required this.row});
  final WorkRow row;

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final r = row;
    final name = r.json['name'] as String? ?? '';
    return Card(
      child: ListTile(
        key: Key('animal-${r.id}'),
        leading: Icon(r.json['sex'] == 'm' ? Icons.male : Icons.female),
        title: Text(name.isEmpty ? '${r.json['tag']}' : '${r.json['tag']} · $name'),
        subtitle: Text(
          [
            animalStatusLabel(l, r.status),
            if (r.json['last_weight_kg'] != null) l.lastWeightKg('${r.json['last_weight_kg']}'),
            if (r.pending) l.waitingToSync,
          ].join(' · '),
        ),
        onTap: r.pending ? null : () => context.push('/livestock/animal/${r.id}'),
      ),
    );
  }
}

class _List extends ConsumerWidget {
  const _List({required this.table, required this.empty, required this.item, this.filters});
  final String table;
  final Widget empty;
  final Widget? filters;
  final Widget Function(BuildContext, WorkRow) item;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final state = ref.watch(workListProvider(table));
    final ctrl = ref.read(workListProvider(table).notifier);
    return ContentWidth(
      child: PagedListView<WorkRow>(
        state: state,
        onRefresh: ctrl.refresh,
        onLoadMore: ctrl.loadMore,
        header: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            SearchFilterBar(
              hint: AppLocalizations.of(context).search,
              onSearch: (q) =>
                  ctrl.setQuery(state.query.copyWith(q: q, sort: q.isEmpty ? ctrl.initialQuery.sort : 'relevance')),
            ),
            ?filters,
          ],
        ),
        empty: empty,
        itemBuilder: item,
      ),
    );
  }
}

String _inDays(int n) => ymd(DateTime.now().add(Duration(days: n)));

/// Doses due in the next 14 days (overdue first) and births expected in the next 30 (M12-B2). Cached for offline.
final livestockDueProvider = FutureProvider.autoDispose<(List<WorkRow>, List<WorkRow>)>((ref) async {
  final repo = ref.read(workRepositoryProvider);
  final doses = await repo.list(
    'animal_events',
    ListQuery(sort: 'next_due_on', limit: 100, filters: {'due': 'true', 'next_due_on][lte': _inDays(14)}),
    null,
  );
  final births = await repo.list(
    'animals',
    ListQuery(
      sort: 'expected_birth_on',
      limit: 100,
      filters: {'expected_birth_on][lte': _inDays(30), 'status][in': 'pregnant,dry'},
    ),
    null,
  );
  return (
    [for (final r in doses.items) if (!r.pending) r],
    [for (final r in births.items) if (!r.pending) r],
  );
});

class DueList extends ConsumerWidget {
  const DueList({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final today = ymd(DateTime.now());
    final async = ref.watch(livestockDueProvider);
    Widget head(String t) => Padding(
      padding: const EdgeInsets.fromLTRB(0, Tokens.md, 0, Tokens.xs),
      child: Text(t, style: Theme.of(context).textTheme.titleMedium),
    );
    Widget none() => Padding(padding: const EdgeInsets.all(Tokens.sm), child: Text(l.nothingDueLivestock));
    return ContentWidth(
      child: RefreshIndicator(
        onRefresh: () async => ref.invalidate(livestockDueProvider),
        child: async.when(
          loading: () => const Center(child: CircularProgressIndicator()),
          error: (e, _) =>
              ErrorState(message: ApiException.from(e).message, onRetry: () => ref.invalidate(livestockDueProvider)),
          data: (d) => ListView(
            padding: const EdgeInsets.fromLTRB(Tokens.md, 0, Tokens.md, 96),
            children: [
              head(l.dosesDue),
              if (d.$1.isEmpty) none(),
              for (final e in d.$1)
                Card(
                  child: ListTile(
                    key: Key('due-${e.id}'),
                    leading: Icon(eventIcon(e.kind ?? 'note')),
                    title: Text(
                      [
                        e.json['animal_tag'] ?? e.json['group_name'] ?? '',
                        eventKindLabel(l, e.kind ?? 'note'),
                        ?e.json['item_name'],
                      ].join(' · '),
                      maxLines: 2,
                      overflow: TextOverflow.ellipsis,
                    ),
                    subtitle: Text(
                      '${l.nextDoseOn}: ${e.json['next_due_on']}'
                      '${(e.json['next_due_on'] as String).compareTo(today) < 0 ? ' · ${l.overdue}' : ''}',
                    ),
                    onTap: () => context.push(
                      e.json['animal_id'] != null
                          ? '/livestock/animal/${e.json['animal_id']}'
                          : '/livestock/group/${e.json['group_id']}',
                    ),
                  ),
                ),
              head(l.birthsExpected),
              if (d.$2.isEmpty) none(),
              for (final a in d.$2)
                Card(
                  child: ListTile(
                    key: Key('due-birth-${a.id}'),
                    leading: const Icon(Icons.child_friendly_outlined),
                    title: Text('${a.json['tag']} ${a.json['name'] ?? ''}'.trim()),
                    subtitle: Text(l.expectedBirthOn('${a.json['expected_birth_on']}')),
                    onTap: () => context.push('/livestock/animal/${a.id}'),
                  ),
                ),
            ],
          ),
        ),
      ),
    );
  }
}
