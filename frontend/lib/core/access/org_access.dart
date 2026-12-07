import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../features/auth/application/auth_controller.dart';
import '../network/api_client.dart';
import '../network/api_exception.dart';
import '../storage/local_cache.dart';

/// The signed-in member's effective rights (`GET /v1/org/access`, RULES §1). The UI uses it only to
/// hide what the role cannot do; the server enforces every rule regardless.
class OrgAccess {
  const OrgAccess({this.codes, this.isOwner = false, this.seeMoney = true, this.planState = 'ok', this.planExpiresAt});

  /// null = not known yet (loading, offline with no copy): everything is shown and the server decides.
  final Set<String>? codes;
  final bool isOwner;
  final bool seeMoney;

  /// ok | grace (plan expired, still writable for 14 days) | expired (read-only: writes answer 402 plan_expired).
  final String planState;
  final DateTime? planExpiresAt;

  bool can(String code) => isOwner || codes == null || codes!.contains(code);

  factory OrgAccess.fromJson(Map<String, dynamic> j) => OrgAccess(
    codes: {for (final c in (j['permissions'] as List? ?? const [])) c as String},
    isOwner: j['is_owner'] == true,
    seeMoney: j['see_money'] != false,
    planState: j['plan_state'] as String? ?? 'ok',
    planExpiresAt: DateTime.tryParse(j['plan_expires_at'] as String? ?? '')?.toLocal(),
  );
}

class OrgAccessController extends AsyncNotifier<OrgAccess> {
  @override
  Future<OrgAccess> build() async {
    final auth = ref.watch(authControllerProvider); // reload on sign-in / sign-out / user change
    if (auth is! AuthSignedIn || auth.user.isPlatformAdmin) return const OrgAccess();
    final key = 'access:${auth.user.id}';
    try {
      final r = await ref.read(dioProvider).get<Map<String, dynamic>>('/v1/org/access');
      await LocalCache.putJson(key, r.data);
      return OrgAccess.fromJson(r.data!);
    } catch (e) {
      final cached = LocalCache.getJson<Map<String, dynamic>>(key);
      if (cached != null) return OrgAccess.fromJson(cached);
      if (ApiException.from(e).isOffline) return const OrgAccess();
      return const OrgAccess(); // unknown: show, the server refuses with a message
    }
  }
}

final orgAccessProvider = AsyncNotifierProvider<OrgAccessController, OrgAccess>(OrgAccessController.new);

/// `ref.watch(canProvider('activities.edit'))` → hide a button the role cannot use.
final canProvider = Provider.family<bool, String>((ref, code) => ref.watch(orgAccessProvider).value?.can(code) ?? true);
