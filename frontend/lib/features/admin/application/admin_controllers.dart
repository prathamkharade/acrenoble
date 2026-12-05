import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/pagination/paged.dart';
import '../data/admin_repository.dart';

class AdminOrgsController extends PagedNotifier<AdminOrg> {
  @override
  ListQuery get initialQuery => const ListQuery(sort: '-created_at');

  @override
  Future<PageData<AdminOrg>> fetch(ListQuery query, String? cursor) => ref.read(adminRepositoryProvider).orgs(query, cursor);

  Future<void> update(AdminOrg o, Map<String, dynamic> changes) async {
    final saved = await ref.read(adminRepositoryProvider).updateOrg(o, changes);
    upsertLocal(saved, (a, b) => a.id == b.id);
  }
}

final adminOrgsProvider = NotifierProvider<AdminOrgsController, PagedState<AdminOrg>>(AdminOrgsController.new);

/// Catalogue review queue; defaults to pending items, oldest first.
class AdminCatalogController extends PagedNotifier<CatalogItem> {
  @override
  ListQuery get initialQuery => const ListQuery(filters: {'status': 'pending'}, sort: 'created_at');

  @override
  Future<PageData<CatalogItem>> fetch(ListQuery query, String? cursor) => ref.read(adminRepositoryProvider).catalog(query, cursor);

  Future<void> review(CatalogItem x, String action, {String note = ''}) async {
    final saved = await ref.read(adminRepositoryProvider).review(x.id, action, note: note);
    _replace(saved);
  }

  Future<void> merge(CatalogItem x, String into) async => _replace(await ref.read(adminRepositoryProvider).merge(x.id, into));

  void _replace(CatalogItem saved) {
    final f = state.query.filters['status'];
    if (f != null && f.isNotEmpty && f != saved.status) {
      removeLocal((i) => i.id == saved.id); // left the filtered view
    } else {
      upsertLocal(saved, (a, b) => a.id == b.id);
    }
  }
}

final adminCatalogProvider = NotifierProvider<AdminCatalogController, PagedState<CatalogItem>>(AdminCatalogController.new);

class PlansController extends AsyncNotifier<List<Plan>> {
  @override
  Future<List<Plan>> build() => ref.read(adminRepositoryProvider).plans();

  Future<void> save(Plan? p, Map<String, dynamic> body) async {
    await ref.read(adminRepositoryProvider).savePlan(p, body);
    ref.invalidateSelf();
  }
}

final plansProvider = AsyncNotifierProvider<PlansController, List<Plan>>(PlansController.new);

/// Values of one lookup list (selected in the Lookups tab).
class LookupValuesController extends AsyncNotifier<List<LookupValue>> {
  LookupValuesController(this.listKey);
  final String listKey;

  @override
  Future<List<LookupValue>> build() => ref.read(adminRepositoryProvider).lookupValues(listKey);

  Future<void> _then(Future<void> f) async {
    await f;
    ref.invalidateSelf();
  }

  Future<void> add(String code, Map<String, String> labels) => _then(ref.read(adminRepositoryProvider).addLookupValue(listKey, code, labels));
  Future<void> rename(LookupValue v, Map<String, String> labels) =>
      _then(ref.read(adminRepositoryProvider).updateLookupValue(v.id, {'labels': labels}));
  Future<void> setActive(LookupValue v, bool active) =>
      _then(ref.read(adminRepositoryProvider).updateLookupValue(v.id, {'active': active}));
  Future<void> merge(LookupValue v, String into) => _then(ref.read(adminRepositoryProvider).mergeLookupValue(v.id, into));
}

final lookupValuesProvider =
    AsyncNotifierProvider.family<LookupValuesController, List<LookupValue>, String>(LookupValuesController.new);

class LookupListsController extends AsyncNotifier<List<Map<String, dynamic>>> {
  @override
  Future<List<Map<String, dynamic>>> build() => ref.read(adminRepositoryProvider).lookupLists();
}

final lookupListsProvider = AsyncNotifierProvider<LookupListsController, List<Map<String, dynamic>>>(LookupListsController.new);
