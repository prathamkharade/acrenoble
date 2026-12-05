import 'package:app/core/pagination/paged.dart';
import 'package:app/features/admin/data/admin_repository.dart';
import 'package:app/features/admin/presentation/admin_page.dart';
import 'package:app/features/auth/application/auth_controller.dart';
import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _SignedInAdmin extends AuthController {
  @override
  AuthState build() => const AuthSignedIn(User(id: 'a1', username: 'root', platformRole: 'super_admin'));
}

final _before = List.generate(19, (i) => 'State A$i');

class _FakeRepo extends AdminRepository {
  _FakeRepo() : super(Dio());
  Map<String, dynamic>? enrolled;

  @override
  Future<PageData<AdminOrg>> orgs(ListQuery q, String? cursor) async => const PageData([]);
  @override
  Future<List<Plan>> plans() async => const [];
  @override
  Future<List<Map<String, dynamic>>> states() async => [
        // As many as the real seed (36 states/UTs), so the menu has to scroll.
        for (final n in [..._before, 'Maharashtra', ...List.generate(16, (i) => 'State Z$i')]) {'id': 'id-$n', 'name': n},
      ];
  @override
  Future<List<Map<String, dynamic>>> lookupLists() async => [
        for (final n in ['Feature type', 'Field status', 'Growth stage', 'Irrigation method', 'Season', 'Soil type'])
          {'key': n.toLowerCase().replaceAll(' ', '_'), 'names': {'en': n}, 'version': 1},
      ];
  @override
  Future<List<LookupValue>> lookupValues(String key) async => [
        LookupValue({'id': 'v-$key', 'code': 'x', 'labels': {'en': 'Value of $key'}, 'active': true}),
      ];
  @override
  Future<Map<String, dynamic>> enrol(Map<String, dynamic> body) async {
    enrolled = body;
    return {
      'org': {},
      'owner': {'id': 'u1', 'username': '${body['code']}.${(body['owner'] as Map)['login']}', 'temporary_password': 'Temp-Pass-123'},
    };
  }
}

void main() {
  testWidgets('admin enrols a farm: state dropdown, adult check, temporary password shown', (t) async {
    final repo = _FakeRepo();
    await t.pumpWidget(ProviderScope(
      overrides: [
        authControllerProvider.overrideWith(_SignedInAdmin.new),
        adminRepositoryProvider.overrideWithValue(repo),
      ],
      child: const MaterialApp(home: AdminPage()),
    ));
    await t.pumpAndSettle();
    expect(find.text('Admin panel'), findsOneWidget);

    await t.tap(find.text('Enrol farm'));
    await t.pumpAndSettle();
    await t.enterText(find.widgetWithText(TextField, 'Farm code (username prefix)'), 'greenacre');
    await t.enterText(find.widgetWithText(TextField, 'Farm name'), 'Green Acre');
    await t.tap(find.byType(DropdownMenu<String>));
    await t.pumpAndSettle();
    await t.enterText(find.byType(DropdownMenu<String>), 'Mahar');
    await t.pumpAndSettle();
    await t.tap(find.widgetWithText(MenuItemButton, 'Maharashtra'));
    await t.pumpAndSettle();
    await t.enterText(find.widgetWithText(TextField, 'Owner name'), 'Asha');
    await t.enterText(find.widgetWithText(TextField, 'Owner login (after the dot)'), 'asha');
    await t.tap(find.text('The owner is 18 or older'));
    await t.tap(find.widgetWithText(FilledButton, 'Enrol'));
    await t.pumpAndSettle();

    expect(repo.enrolled?['region_id'], 'id-Maharashtra');
    expect(repo.enrolled?['age_confirmed'], true);
    expect(find.textContaining('Password: Temp-Pass-123'), findsOneWidget);
  });

  testWidgets('lookups: filter, pick a list, its values load', (t) async {
    await t.pumpWidget(ProviderScope(
      overrides: [
        authControllerProvider.overrideWith(_SignedInAdmin.new),
        adminRepositoryProvider.overrideWithValue(_FakeRepo()),
      ],
      child: const MaterialApp(home: AdminPage()),
    ));
    await t.pumpAndSettle();
    await t.tap(find.text('Lookups'));
    await t.pumpAndSettle();
    expect(find.text('Choose a list to see and edit its values'), findsOneWidget);
    await t.enterText(find.widgetWithText(TextField, 'Filter lists'), 'soil');
    await t.pumpAndSettle();
    expect(find.widgetWithText(ChoiceChip, 'Season'), findsNothing, reason: 'filter hides other lists');
    await t.tap(find.widgetWithText(ChoiceChip, 'Soil type'));
    await t.pumpAndSettle();
    expect(find.text('Value of soil_type'), findsOneWidget);
  });
}
