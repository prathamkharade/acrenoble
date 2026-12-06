import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/pagination/paged.dart';
import '../data/harvest_repository.dart';

/// Lots (/v1/lots) or sales (/v1/sales), newest first.
class HarvestListController extends PagedNotifier<HarvestRow> {
  HarvestListController(this.path);
  final String path;

  @override
  ListQuery get initialQuery => const ListQuery(sort: '-date');

  @override
  Future<PageData<HarvestRow>> fetch(ListQuery query, String? cursor) =>
      ref.read(harvestRepositoryProvider).list(path, query, cursor);
}

final harvestListProvider = NotifierProvider.autoDispose.family<HarvestListController, PagedState<HarvestRow>, String>(
  HarvestListController.new,
);

/// A lot's trace (places, chemicals, people, sales).
final traceProvider = FutureProvider.autoDispose.family<Map<String, dynamic>, String>(
  (ref, lotId) => ref.read(harvestRepositoryProvider).trace(lotId),
);
