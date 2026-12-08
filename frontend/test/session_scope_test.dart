// A list loaded by one user must not be shown to the next user who signs in on the same phone (found by the
// Android e2e: after the owner signed out, a field worker's Work tab still held the owner's task list).
import 'package:app/app/session_scope.dart';
import 'package:app/features/auth/application/auth_controller.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Auth extends AuthController {
  @override
  AuthState build() => const AuthSignedIn(User(id: 'owner', orgId: 'o1'));
  void become(AuthState s) => state = s;
}

/// Stands in for a list provider: app-wide, kept alive, loaded once.
class _Rows extends Notifier<List<String>> {
  @override
  List<String> build() => const [];
  void load(List<String> rows) => state = rows;
}

final _rowsProvider = NotifierProvider<_Rows, List<String>>(_Rows.new);

class _Page extends ConsumerWidget {
  const _Page();
  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final auth = ref.watch(authControllerProvider);
    final rows = ref.watch(_rowsProvider);
    return Directionality(
      textDirection: TextDirection.ltr,
      child: Text('${auth is AuthSignedIn ? auth.user.id : 'signed out'}: ${rows.join(',')}'),
    );
  }
}

void main() {
  testWidgets('signing out drops everything the last user loaded', (t) async {
    await t.pumpWidget(SessionScope(overrides: [authControllerProvider.overrideWith(_Auth.new)], child: const _Page()));
    final c1 = ProviderScope.containerOf(t.element(find.byType(_Page)));
    c1.read(_rowsProvider.notifier).load(['Owner task']);
    await t.pump();
    expect(find.text('owner: Owner task'), findsOneWidget);

    (c1.read(authControllerProvider.notifier) as _Auth).become(const AuthSignedOut());
    await t.pump();
    await t.pump();
    final c2 = ProviderScope.containerOf(t.element(find.byType(_Page)));
    expect(identical(c1, c2), isFalse, reason: 'a fresh container after the session ended');
    expect(c2.read(_rowsProvider), isEmpty, reason: 'the owner\'s rows are gone');
    expect(find.textContaining('Owner task'), findsNothing);
  });

  testWidgets('a session that stays signed in keeps its container', (t) async {
    await t.pumpWidget(SessionScope(overrides: [authControllerProvider.overrideWith(_Auth.new)], child: const _Page()));
    final c1 = ProviderScope.containerOf(t.element(find.byType(_Page)));
    c1.read(_rowsProvider.notifier).load(['Mine']);
    (c1.read(authControllerProvider.notifier) as _Auth).become(const AuthSignedIn(User(id: 'owner', orgId: 'o1')));
    await t.pump();
    expect(identical(ProviderScope.containerOf(t.element(find.byType(_Page))), c1), isTrue);
    expect(find.text('owner: Mine'), findsOneWidget);
  });
}
