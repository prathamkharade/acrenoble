import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/pagination/paged.dart';
import '../data/records_repository.dart';

/// One records list (/v1/absences, /v1/knowledge, /v1/documents, /v1/incidents, /v1/waste-records)
/// in the server's default order for that list.
class RecordListController extends PagedNotifier<RecordRow> {
  RecordListController(this.path);
  final String path;

  @override
  ListQuery get initialQuery => const ListQuery();

  @override
  Future<PageData<RecordRow>> fetch(ListQuery query, String? cursor) =>
      ref.read(recordsRepositoryProvider).list(path, query, cursor);
}

final recordListProvider = NotifierProvider.autoDispose.family<RecordListController, PagedState<RecordRow>, String>(
  RecordListController.new,
);
