import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart';
import 'animal_page.dart';
import 'livestock_page.dart';
import 'livestock_specs.dart';

/// One herd / flock: details, its animals (or head count for a flock kept as a number), group events.
class GroupPage extends ConsumerWidget {
  const GroupPage({super.key, required this.groupId});
  final String groupId;

  void _reload(WidgetRef ref) {
    ref.invalidate(livestockRowProvider(('animal_groups', groupId)));
    ref.invalidate(livestockChildrenProvider);
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final async = ref.watch(livestockRowProvider(('animal_groups', groupId)));
    final canCreate = ref.watch(canProvider('livestock.create'));
    final canEdit = ref.watch(canProvider('livestock.edit'));
    final forms = LivestockForms(ref, context);
    final g = async.value;
    return Scaffold(
      appBar: AppBar(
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
                  _reload(ref);
                }
              },
            ),
        ],
      ),
      floatingActionButton: g != null && canCreate
          ? FloatingActionButton.extended(
              key: const Key('group-record'),
              onPressed: () async {
                if (await forms.recordEvent(groupId: g.id)) _reload(ref);
              },
              icon: const Icon(Icons.add),
              label: Text(l.record),
            )
          : null,
      body: async.when(
        loading: () => const Center(child: CircularProgressIndicator()),
        error: (e, _) => ErrorState(message: ApiException.from(e).message, onRetry: () => _reload(ref)),
        data: (g) {
          final animals = ref.watch(livestockChildrenProvider(('animals', 'group_id', g.id, 'tag')));
          return ContentWidth(
            child: RefreshIndicator(
              onRefresh: () async => _reload(ref),
              child: ListView(
                padding: const EdgeInsets.all(Tokens.md),
                children: [
                  Card(
                    child: ListTile(
                      leading: Icon(g.kind == 'flock' ? Icons.egg_outlined : Icons.groups_outlined),
                      title: Text(groupKindLabel(l, g.kind ?? 'herd')),
                      subtitle: Text(
                        [
                          if (g.json['head_count'] != null) l.headCountValue((g.json['head_count'] as num).toInt()),
                          if (g.json['started_on'] != null) '${l.groupStartedOn}: ${g.json['started_on']}',
                          if ((g.json['notes'] as String? ?? '').isNotEmpty) '${g.json['notes']}',
                        ].join(' · '),
                      ),
                    ),
                  ),
                  if (canCreate)
                    Wrap(
                      spacing: Tokens.sm,
                      children: [
                        TextButton.icon(
                          key: const Key('group-add-animal'),
                          onPressed: () => forms.addAnimal(group: g),
                          icon: const Icon(Icons.add),
                          label: Text(l.addAnimal),
                        ),
                        TextButton.icon(
                          key: const Key('group-add-several'),
                          onPressed: () => forms.addSeveral(g),
                          icon: const Icon(Icons.playlist_add),
                          label: Text(l.addSeveral),
                        ),
                      ],
                    ),
                  animals.when(
                    loading: () => const LinearProgressIndicator(),
                    error: (e, _) => Text(ApiException.from(e).message),
                    data: (rows) {
                      final here = [
                        for (final r in rows)
                          if (!exitStatuses.contains(r.status)) r,
                      ];
                      return Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Padding(
                            padding: const EdgeInsets.symmetric(vertical: Tokens.sm),
                            child: Text(l.animalCount(here.length), style: Theme.of(context).textTheme.titleMedium),
                          ),
                          for (final r in here) AnimalTile(row: r),
                        ],
                      );
                    },
                  ),
                  const SizedBox(height: Tokens.md),
                  Text(l.animalHistory, style: Theme.of(context).textTheme.titleMedium),
                  EventTimeline(filter: 'group_id', id: g.id),
                ],
              ),
            ),
          );
        },
      ),
    );
  }
}
