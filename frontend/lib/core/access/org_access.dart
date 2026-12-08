import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../features/auth/application/auth_controller.dart';
import '../network/api_client.dart';
import '../network/api_exception.dart';
import '../storage/local_cache.dart';

/// The signed-in member's effective rights (`GET /v1/org/access`, RULES §1). The UI uses it only to
/// hide what the role cannot do; the server enforces every rule regardless.
class OrgAccess {
  const OrgAccess({
    this.codes,
    this.isOwner = false,
    this.seeMoney = true,
    this.planState = 'ok',
    this.planExpiresAt,
    this.modulesOff = const {},
  });

  /// null = not known yet (loading, offline with no copy): everything is shown and the server decides.
  final Set<String>? codes;
  final bool isOwner;
  final bool seeMoney;

  /// ok | grace (plan expired, still writable for 14 days) | expired (read-only: writes answer 402 plan_expired).
  final String planState;
  final DateTime? planExpiresAt;

  /// Optional modules the org has not switched on (Settings, Farm settings): hidden for everyone, owners included.
  final Set<String> modulesOff;

  bool can(String code) {
    final dot = code.indexOf('.');
    if (dot > 0 && modulesOff.contains(code.substring(0, dot))) return false;
    return isOwner || codes == null || codes!.contains(code);
  }

  factory OrgAccess.fromJson(Map<String, dynamic> j) => OrgAccess(
    codes: {for (final c in (j['permissions'] as List? ?? const [])) c as String},
    isOwner: j['is_owner'] == true,
    seeMoney: j['see_money'] != false,
    planState: j['plan_state'] as String? ?? 'ok',
    planExpiresAt: DateTime.tryParse(j['plan_expires_at'] as String? ?? '')?.toLocal(),
    modulesOff: {for (final m in (j['modules_off'] as List? ?? const [])) m as String},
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

/// false only when the role is known to lack see_money: hide amount fields and totals.
final seeMoneyProvider = Provider<bool>((ref) => ref.watch(orgAccessProvider).value?.seeMoney ?? true);

/// Codes that open each shell tab (any one is enough). Today and Settings are always shown.
const tabViewCodes = <int, List<String>>{
  1: ['structure.view'],
  2: ['activities.view'],
  3: ['people.view', 'attendance.create', 'expenses.view'],
  5: ['livestock.view'],
};

/// Shell branches in display order: Animals (branch 5, added in M12) sits before Settings.
const tabOrder = [0, 1, 2, 3, 5, 4];

/// Tabs of optional modules: shown only once the codes are known (server or cached copy) and the module is on.
const _optionalTabs = {5};

/// Branch indexes of the shell tabs the member may open, in order.
final visibleTabsProvider = Provider<List<int>>((ref) {
  final a = ref.watch(orgAccessProvider).value;
  return [
    for (final i in tabOrder)
      if (_optionalTabs.contains(i)
          ? a?.codes != null && tabViewCodes[i]!.any(a!.can)
          : (a == null || (tabViewCodes[i]?.any(a.can) ?? true)))
        i,
  ];
});
