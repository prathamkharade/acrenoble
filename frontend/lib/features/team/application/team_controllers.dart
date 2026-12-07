import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/pagination/paged.dart';
import '../data/team_repository.dart';

/// Members, name order; inactive members are listed too (with a label) so they can be re-enabled.
class MembersController extends PagedNotifier<Member> {
  @override
  ListQuery get initialQuery => const ListQuery(sort: 'name', limit: 50);

  @override
  Future<PageData<Member>> fetch(ListQuery query, String? cursor) =>
      ref.read(teamRepositoryProvider).members(query, cursor);
}

final membersProvider = NotifierProvider.autoDispose<MembersController, PagedState<Member>>(MembersController.new);

final rolesProvider = FutureProvider.autoDispose<List<Role>>((ref) => ref.read(teamRepositoryProvider).roles());

final permModulesProvider = FutureProvider.autoDispose<List<PermModule>>(
  (ref) => ref.read(teamRepositoryProvider).permissions(),
);

final orgInfoProvider = FutureProvider.autoDispose<Map<String, dynamic>>(
  (ref) => ref.read(teamRepositoryProvider).org(),
);
