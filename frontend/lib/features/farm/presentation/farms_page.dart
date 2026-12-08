import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/access/org_access.dart';
import '../../../core/format/area_units.dart';
import '../../../core/format/org_format.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../application/farm_controllers.dart';
import '../data/farm_repository.dart';

/// Farm tab: all-farms cards → schematic map (APP.md Screens).
class FarmsPage extends ConsumerStatefulWidget {
  const FarmsPage({super.key});
  @override
  ConsumerState<FarmsPage> createState() => _FarmsPageState();
}

class _FarmsPageState extends ConsumerState<FarmsPage> {
  @override
  void initState() {
    super.initState();
    // Keep the offline copy of the structure fresh; failures (offline) are fine.
    unawaited(ref.read(farmRepositoryProvider).sync().then((_) {}, onError: (_) {}));
  }

  Future<void> _create() async {
    final l = AppLocalizations.of(context);
    final name = TextEditingController(), acres = TextEditingController(), place = TextEditingController();
    final unit = ref.read(orgAreaUnitProvider);
    final lang = Localizations.localeOf(context).languageCode;
    final ok = await showDialog<bool>(
      context: context,
      builder: (sheetCtx) => AlertDialog(
        title: Text(l.addFarm),
        content: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            TextField(
              key: const Key('farm-name'),
              controller: name,
              decoration: InputDecoration(labelText: l.name),
              autofocus: true,
            ),
            TextField(
              key: const Key('farm-area'),
              controller: acres,
              keyboardType: const TextInputType.numberWithOptions(decimal: true),
              decoration: InputDecoration(labelText: l.areaIn(unit.label(lang))),
            ),
            TextField(
              controller: place,
              decoration: InputDecoration(labelText: l.villageOrCity, helperText: l.villageHelp, helperMaxLines: 3),
            ),
          ],
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(sheetCtx, false), child: Text(l.cancel)),
          FilledButton(key: const Key('farm-save'), onPressed: () => Navigator.pop(sheetCtx, true), child: Text(l.save)),
        ],
      ),
    );
    if (ok != true || name.text.trim().isEmpty) return;
    final a = double.tryParse(acres.text.trim());
    try {
      final f = await ref.read(farmsProvider.notifier).add({
        'name': name.text.trim(),
        if (a != null && a > 0) 'total_area_m2': unit.toM2(a),
        'area_unit': unit.code,
        if (place.text.trim().isNotEmpty) 'place_text': place.text.trim(),
      });
      if (mounted) unawaited(context.push('/farm/${f.id}'));
    } catch (e) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
    }
  }

  String _area(num m2) {
    final u = ref.watch(orgAreaUnitProvider);
    final lang = Localizations.localeOf(context).languageCode;
    final f = ref.watch(orgFormatProvider).value ?? const OrgFormat();
    return f.area(m2, u.toBase, uiLocale: lang, unitLabel: u.label(lang));
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final state = ref.watch(farmsProvider);
    final ctrl = ref.read(farmsProvider.notifier);
    return Scaffold(
      appBar: AppBar(title: Text(l.farms)),
      floatingActionButton: !ref.watch(canProvider('structure.create'))
          ? null
          : FloatingActionButton.extended(heroTag: null, 
        key: const Key('farm-add'),
        onPressed: _create,
        icon: const Icon(Icons.add),
        label: Text(l.addFarm),
      ),
      body: ContentWidth(
        child: PagedListView<Node>(
          state: state,
          onRefresh: ctrl.refresh,
          onLoadMore: ctrl.loadMore,
          header: SearchFilterBar(
            hint: l.search,
            onSearch: (q) => ctrl.setQuery(state.query.copyWith(q: q, sort: q.isEmpty ? 'name' : 'relevance')),
          ),
          empty: EmptyState(icon: Icons.agriculture_outlined, title: l.noFarms, message: l.noFarmsBody),
          itemBuilder: (context, f) => Card(
            child: ListTile(
              leading: const Icon(Icons.agriculture_outlined),
              title: Text(f.name),
              subtitle: f.areaM2 == null ? null : Text(_area(f.areaM2!)),
              trailing: const Icon(Icons.chevron_right),
              onTap: () => context.push('/farm/${f.id}'),
            ),
          ),
        ),
      ),
    );
  }
}
