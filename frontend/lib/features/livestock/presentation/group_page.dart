import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../work/data/work_repository.dart';
import 'animal_page.dart';
import 'feed.dart';
import 'livestock_page.dart';
import 'livestock_specs.dart';
import 'production.dart';

/// One herd / flock, animal by animal like the plants of a plot: its animals page by page (tap to open, long-press
/// to select, "Select all" for the whole group) with record / move / sold-or-died for the selection in one request,
/// add one or any number of animals, and the group's history (edit or delete any event).
class GroupPage extends ConsumerStatefulWidget {
  const GroupPage({super.key, required this.groupId});
  final String groupId;
  @override
  ConsumerState<GroupPage> createState() => _GroupPageState();
}

class _GroupPageState extends ConsumerState<GroupPage> with TickerProviderStateMixin {
  late final TabController _tc = TabController(length: 4, vsync: this)..addListener(() => setState(() {}));
  final _selected = <String>{};
  bool _all = false; // the whole group (sent without animal_ids)

  @override
  void dispose() {
    _tc.dispose();
    super.dispose();
  }

  void _reload() {
    ref.invalidate(livestockRowProvider(('animal_groups', widget.groupId)));
    ref.invalidate(livestockChildrenProvider);
    ref.invalidate(groupAnimalsProvider(widget.groupId));
  }

  void _clear() => setState(() {
    _selected.clear();
    _all = false;
  });

  void _toggle(String id) => setState(() {
    _all = false;
    _selected.contains(id) ? _selected.remove(id) : _selected.add(id);
  });

  Future<void> _bulk(Future<bool> Function(String, Set<String>?) action) async {
    if (await action(widget.groupId, _all ? null : {..._selected})) _clear();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final async = ref.watch(livestockRowProvider(('animal_groups', widget.groupId)));
    final canCreate = ref.watch(canProvider('livestock.create'));
    final canEdit = ref.watch(canProvider('livestock.edit'));
    final canSell = canEdit && ref.watch(seeMoneyProvider);
    final forms = LivestockForms(ref, context);
    final g = async.value;
    final animalCount = (g?.json['animal_count'] as num?)?.toInt() ?? 0;
    final selecting = _all || _selected.isNotEmpty;
    final n = _all ? animalCount : _selected.length;
    return Scaffold(
      appBar: selecting
          ? AppBar(
              leading: IconButton(
                key: const Key('selection-clear'),
                tooltip: l.cancel,
                icon: const Icon(Icons.close),
                onPressed: _clear,
              ),
              title: Text(l.animalsSelected(n)),
            )
          : AppBar(
              title: Text(g?.title ?? l.animalGroup),
              actions: [
                if (g != null && canEdit)
                  IconButton(
                    key: const Key('group-edit'),
                    tooltip: l.edit,
                    icon: const Icon(Icons.edit_outlined),
                    onPressed: () async {
                      if (await forms.edit('animal_groups', g)) {
                        if (!context.mounted) return;
                        _reload();
                      }
                    },
                  ),
              ],
              bottom: TabBar(
                controller: _tc,
                isScrollable: true,
                tabAlignment: TabAlignment.start,
                tabs: [
                  Tab(key: const Key('group-tab-animals'), text: l.animals),
                  Tab(key: const Key('group-tab-production'), text: l.productionTab),
                  Tab(key: const Key('group-tab-feed'), text: l.feedTab),
                  Tab(key: const Key('group-tab-history'), text: l.animalHistory),
                ],
              ),
            ),
      bottomNavigationBar: !selecting
          ? null
          : _BulkBar(
              actions: [
                if (canCreate) ('bulk-record', Icons.vaccines_outlined, l.record, () => _bulk(forms.bulkRecord)),
                if (canCreate) ('bulk-move', Icons.swap_horiz, l.moveAnimal, () => _bulk(forms.bulkMove)),
                if (canEdit) ('bulk-exit', Icons.logout, l.animalLeft, () => _bulk(forms.bulkExit)),
                if (canSell)
                  (
                    'bulk-sell',
                    Icons.sell_outlined,
                    l.sellAnimals,
                    () => _bulk(
                      (gid, ids) => ProductionForms(ref, context).sell(gid, ids: ids, all: ids == null),
                    ),
                  ),
              ],
            ),
      body: async.when(
        loading: () => const Center(child: CircularProgressIndicator()),
        error: (e, _) => ErrorState(message: ApiException.from(e).message, onRetry: _reload),
        data: (g) => selecting
            ? _animals(context, g, l, canCreate)
            : TabBarView(
                controller: _tc,
                children: [
                  _animals(context, g, l, canCreate),
                  ContentWidth(
                    child: RefreshIndicator(
                      onRefresh: () async => _reload(),
                      child: ListView(
                        key: const Key('group-production-list'),
                        padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.md, Tokens.md, 96),
                        children: [
                          if (canCreate)
                            Wrap(
                              spacing: Tokens.sm,
                              runSpacing: Tokens.sm,
                              children: [
                                FilledButton.icon(
                                  key: const Key('group-session'),
                                  onPressed: () async {
                                    await context.push('/livestock/group/${g.id}/session');
                                    _reload();
                                  },
                                  icon: const Icon(Icons.water_drop_outlined),
                                  label: Text(l.productionSession),
                                ),
                                OutlinedButton.icon(
                                  key: const Key('group-record-production'),
                                  onPressed: () async {
                                    if (await ProductionForms(
                                      ref,
                                      context,
                                    ).record(groupId: g.id, product: g.kind == 'flock' ? 'eggs' : 'milk')) {
                                      _reload();
                                    }
                                  },
                                  icon: const Icon(Icons.add),
                                  label: Text(l.recordProduction),
                                ),
                                if (canSell && g.json['head_count'] != null)
                                  OutlinedButton.icon(
                                    key: const Key('group-sell-count'),
                                    onPressed: () async {
                                      if (await ProductionForms(ref, context).sell(g.id)) _reload();
                                    },
                                    icon: const Icon(Icons.sell_outlined),
                                    label: Text(l.sellAnimals),
                                  ),
                              ],
                            ),
                          ProductionList(filter: 'group_id', id: g.id),
                        ],
                      ),
                    ),
                  ),
                  FeedTab(group: g),
                  ContentWidth(
                    child: RefreshIndicator(
                      onRefresh: () async => _reload(),
                      child: ListView(
                        // room below the last row so the Record button never covers it
                        padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.md, Tokens.md, 96),
                        children: [EventTimeline(filter: 'group_id', id: g.id)],
                      ),
                    ),
                  ),
                ],
              ),
      ),
    );
  }

  Widget _animals(BuildContext context, WorkRow g, AppLocalizations l, bool canCreate) {
    final state = ref.watch(groupAnimalsProvider(g.id));
    final ctrl = ref.read(groupAnimalsProvider(g.id).notifier);
    final forms = LivestockForms(ref, context);
    final count = (g.json['animal_count'] as num?)?.toInt() ?? 0;
    final selecting = _all || _selected.isNotEmpty;
    return ContentWidth(
      child: PagedListView<WorkRow>(
        state: state,
        onRefresh: () async => _reload(),
        onLoadMore: ctrl.loadMore,
        header: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          mainAxisSize: MainAxisSize.min,
          children: [
            if (!selecting) // while selecting, "Select all" is the first thing on screen
              Card(
                child: ListTile(
                  leading: Icon(g.kind == 'flock' ? Icons.egg_outlined : Icons.groups_outlined),
                  title: Text(
                    [
                      groupKindLabel(l, g.kind ?? 'herd'),
                      if (count > 0) l.animalCount(count),
                      if (g.json['head_count'] != null) l.headCountValue((g.json['head_count'] as num).toInt()),
                    ].join(' · '),
                  ),
                  subtitle: Text(
                    [
                      if (g.json['started_on'] != null) '${l.groupStartedOn}: ${g.json['started_on']}',
                      if ((g.json['notes'] as String? ?? '').isNotEmpty) '${g.json['notes']}',
                    ].join(' · '),
                  ),
                ),
              ),
            if (selecting && !_all && count > _selected.length)
              Align(
                alignment: AlignmentDirectional.centerStart,
                child: TextButton.icon(
                  key: const Key('select-all'),
                  onPressed: () => setState(() => _all = true),
                  icon: const Icon(Icons.select_all),
                  label: Text(l.selectAllAnimals(count)),
                ),
              ),
            if (canCreate && !selecting)
              Wrap(
                spacing: Tokens.sm,
                children: [
                  TextButton.icon(
                    key: const Key('group-add-animal'),
                    onPressed: () async {
                      await forms.addAnimal(group: g);
                      _reload();
                    },
                    icon: const Icon(Icons.add),
                    label: Text(l.addAnimal),
                  ),
                  TextButton.icon(
                    key: const Key('group-add-several'),
                    onPressed: () async {
                      if (await forms.addSeveral(g) > 0) _reload();
                    },
                    icon: const Icon(Icons.playlist_add),
                    label: Text(l.addSeveral),
                  ),
                  TextButton.icon(
                    key: const Key('group-record'),
                    onPressed: () async {
                      if (await forms.recordEvent(groupId: g.id)) _reload();
                    },
                    icon: const Icon(Icons.edit_note),
                    label: Text(l.record),
                  ),
                  TextButton.icon(
                    key: const Key('group-health'),
                    onPressed: () async {
                      if (await forms.recordHealth(groupId: g.id)) _reload();
                    },
                    icon: const Icon(Icons.vaccines_outlined),
                    label: Text(l.healthAction),
                  ),
                  if (count > 0)
                    TextButton.icon(
                      key: const Key('group-select'),
                      onPressed: () => setState(() => _all = true),
                      icon: const Icon(Icons.checklist),
                      label: Text(l.selectAllAnimals(count)),
                    ),
                ],
              ),
          ],
        ),
        empty: EmptyState(icon: Icons.pets_outlined, title: l.noAnimals, message: l.noAnimalsBody),
        itemBuilder: (c, r) {
          if (!selecting) {
            return GestureDetector(
              onLongPress: r.pending ? null : () => _toggle(r.id),
              child: AnimalTile(row: r),
            );
          }
          final on = _all || _selected.contains(r.id);
          return Card(
            child: CheckboxListTile(
              key: Key('select-${r.id}'),
              value: on,
              onChanged: r.pending || _all ? null : (_) => _toggle(r.id),
              title: Text('${r.json['tag']}'),
              subtitle: Text(animalStatusLabel(l, r.status)),
            ),
          );
        },
      ),
    );
  }
}

/// Actions for the selected animals: equal-width icon-over-label buttons, so three fit a 320 px phone at large text.
class _BulkBar extends StatelessWidget {
  const _BulkBar({required this.actions});
  final List<(String, IconData, String, VoidCallback)> actions;

  @override
  Widget build(BuildContext context) => Material(
    elevation: 3,
    color: Theme.of(context).colorScheme.surfaceContainer,
    child: SafeArea(
      top: false,
      child: Row(
        children: [
          for (final (key, icon, label, onTap) in actions)
            Expanded(
              child: InkWell(
                key: Key(key),
                onTap: onTap,
                child: Padding(
                  padding: const EdgeInsets.symmetric(vertical: Tokens.sm, horizontal: 4),
                  child: Column(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Icon(icon),
                      Text(label, textAlign: TextAlign.center, maxLines: 2, overflow: TextOverflow.ellipsis),
                    ],
                  ),
                ),
              ),
            ),
        ],
      ),
    ),
  );
}
