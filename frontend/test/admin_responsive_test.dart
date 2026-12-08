// Admin panel at every screen size (phones to laptop) with normal and large text: every tab, the farm detail,
// the enrol dialog and the lookups tab with as many lists as the real seed (25+). A layout overflow fails the
// test; key controls must be on screen and tappable. English only (the admin panel is not translated).
import 'package:app/core/pagination/paged.dart';
import 'package:app/features/admin/data/admin_repository.dart';
import 'package:app/features/admin/presentation/admin_page.dart';
import 'package:app/features/auth/application/auth_controller.dart';
import 'package:dio/dio.dart';
import 'package:flutter_dotenv/flutter_dotenv.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _SignedInAdmin extends AuthController {
  @override
  AuthState build() => const AuthSignedIn(User(id: 'a1', username: 'root', platformRole: 'super_admin'));
}

const _long = 'Shree Venkateshwara Agro Horticulture Producers';

final _lists = [
  'Activity type',
  'Asset type',
  'Blocked cell reason',
  'Conservation practice',
  'Drainage',
  'Expense category',
  'Feature type',
  'Field status',
  'Grade',
  'Growth stage',
  'Irrigation method',
  'Item category',
  'Job',
  'Land ownership',
  'Planting method',
  'Season',
  'Skill',
  'Slope',
  'Soil type',
  'Test parameter',
  'Document type',
  'Absence reason',
  'Waste stream',
  'Waste handling',
  'Certification',
];

class _Repo extends AdminRepository {
  _Repo() : super(Dio());
  @override
  Future<Map<String, dynamic>> legal() async => {
    'values': {'operator_name': '$_long Private Limited', 'prices_terms': '$_long. ' * 6},
    'version': 2,
    'missing': ['x', 'y'],
    'fields': [
      for (final k in [
        'operator_name',
        'operator_address',
        'privacy_email',
        'grievance_name',
        'prices_terms',
        'liability_cap',
        'jurisdiction_city',
      ])
        {'key': k, 'max': 2000, 'pages': 'both'},
    ],
  };
  @override
  Future<PageData<AdminOrg>> orgs(ListQuery q, String? cursor) async => const PageData([
    AdminOrg({
      'id': 'o1',
      'code': 'venkateshwaraagro',
      'name': _long,
      'status': 'active',
      'plan_id': 'p1',
      'members': 23,
      'version': 1,
      'plan_expires_at': '2027-03-31T00:00:00Z',
    }),
  ]);
  @override
  Future<List<Plan>> plans() async => const [
    Plan({
      'id': 'p1',
      'code': 'standard',
      'name': 'Standard (100 acres, 25 members)',
      'max_members': 25,
      'max_plants': 100000,
      'max_area_m2': 404685.64224,
      'storage_mb': 2000,
      'orgs': 1234,
      'active': true,
      'version': 1,
    }),
  ];
  @override
  Future<List<Map<String, dynamic>>> owners(String orgId) async => [
    {'id': 'u1', 'name': 'Ramachandran Subramanian', 'username': 'venkateshwaraagro.ramachandran'},
  ];
  @override
  Future<List<Map<String, dynamic>>> states() async => [
    for (final n in ['Maharashtra', 'Karnataka', 'Andaman and Nicobar Islands']) {'id': 'id-$n', 'name': n},
  ];
  @override
  Future<PageData<CatalogItem>> catalog(ListQuery q, String? cursor) async => const PageData([
    CatalogItem({
      'id': 'c1',
      'kind': 'pesticide',
      'name': 'Imidacloprid 17.8% SL systemic insecticide',
      'brand': 'Confidor',
      'status': 'pending',
      'reg_status': 'registered',
      'origin_org_id': 'o1',
      'version': 1,
    }),
  ]);
  @override
  Future<List<Map<String, dynamic>>> lookupLists() async => [
    for (final n in _lists)
      {
        'key': n.toLowerCase().replaceAll(' ', '_'),
        'names': {'en': n},
        'version': 1,
      },
  ];
  @override
  Future<List<LookupValue>> lookupValues(String key) async => [
    for (var i = 0; i < 12; i++)
      LookupValue({
        'id': 'v$i',
        'code': 'value_$i',
        'labels': {'en': 'Value $i of $key with a long label', 'hi': 'मान $i'},
        'active': true,
      }),
  ];
}

const _sizes = {
  'phone 320×568': Size(320, 568),
  'phone 360×800': Size(360, 800),
  'phone 412×915': Size(412, 915),
  'phone landscape 800×360': Size(800, 360),
  'tablet 800×1280': Size(800, 1280),
  'small phone landscape 568×320': Size(568, 320),
  'tablet landscape 1280×800': Size(1280, 800),
  'laptop 1366×768': Size(1366, 768),
  'desktop 1920×1080': Size(1920, 1080),
};

Future<void> _pump(WidgetTester t, Size size, double scale) async {
  t.view.physicalSize = size;
  t.view.devicePixelRatio = 1;
  addTearDown(t.view.reset);
  await t.pumpWidget(
    ProviderScope(
      overrides: [
        authControllerProvider.overrideWith(_SignedInAdmin.new),
        adminRepositoryProvider.overrideWithValue(_Repo()),
      ],
      child: MaterialApp(
        builder: (c, child) => MediaQuery(
          data: MediaQuery.of(c).copyWith(textScaler: TextScaler.linear(scale)),
          child: child!,
        ),
        home: const AdminPage(),
      ),
    ),
  );
  await t.pumpAndSettle();
}

Future<void> _tab(WidgetTester t, String name) async {
  final tab = find.widgetWithText(Tab, name);
  await t.ensureVisible(tab);
  await t.pumpAndSettle();
  await t.tap(tab);
  await t.pumpAndSettle();
}

void _onScreen(Finder f, String reason) => expect(f.hitTestable(), findsOneWidget, reason: reason);

void main() {
  final cases = <String, Future<void> Function(WidgetTester)>{
    'Farms': (t) async {
      _onScreen(find.text('Enrol farm'), 'enrol button');
      expect(find.textContaining(_long), findsOneWidget);
    },
    'Farm detail': (t) async {
      await t.tap(find.textContaining(_long));
      await t.pumpAndSettle();
      expect(find.text(_long), findsWidgets);
    },
    'Enrol dialog': (t) async {
      await t.tap(find.text('Enrol farm'));
      await t.pumpAndSettle();
      for (final label in ['Farm code (username prefix)', 'Farm name', 'Owner name', 'Owner login (after the dot)']) {
        final f = find.widgetWithText(TextField, label);
        await t.ensureVisible(f);
        await t.pumpAndSettle();
        _onScreen(f, label);
      }
      final enrol = find.widgetWithText(FilledButton, 'Enrol');
      await t.ensureVisible(enrol);
      await t.pumpAndSettle();
      _onScreen(enrol, 'Enrol button');
    },
    'Catalogue': (t) async {
      await _tab(t, 'Catalogue');
      expect(find.textContaining('Imidacloprid'), findsOneWidget);
    },
    'Catalogue: merge dialog': (t) async {
      await _tab(t, 'Catalogue');
      await t.ensureVisible(find.byType(PopupMenuButton<String>).first);
      await t.pumpAndSettle();
      expect(find.byType(PopupMenuButton<String>).first.hitTestable(), findsOneWidget, reason: 'row menu reachable');
      await t.tap(find.byType(PopupMenuButton<String>).first);
      await t.pumpAndSettle();
      await t.tap(find.text('Merge into…'));
      await t.pumpAndSettle();
      expect(find.textContaining('Merge "Imidacloprid'), findsOneWidget);
    },
    'Lookups (25 lists)': (t) async {
      await _tab(t, 'Lookups');
      _onScreen(find.widgetWithText(TextField, 'Filter lists'), 'filter');
      // the last list is reachable by scrolling the chip row sideways
      await t.scrollUntilVisible(
        find.widgetWithText(ChoiceChip, 'Certification'),
        200,
        scrollable: find.descendant(of: find.byKey(const Key('lookup-lists')), matching: find.byType(Scrollable)),
      );
      await t.tap(find.widgetWithText(ChoiceChip, 'Certification'));
      await t.pumpAndSettle();
      _onScreen(find.byTooltip('Add value'), 'add value button');
      expect(find.textContaining('Value 0 of certification'), findsOneWidget, reason: 'values have room on screen');
    },
    'Lookups: filter + add dialog': (t) async {
      await _tab(t, 'Lookups');
      await t.enterText(find.widgetWithText(TextField, 'Filter lists'), 'soil');
      await t.pumpAndSettle();
      await t.tap(find.widgetWithText(ChoiceChip, 'Soil type'));
      await t.pumpAndSettle();
      await t.tap(find.byTooltip('Add value'));
      await t.pumpAndSettle();
      for (final label in ['Code (never changes)', 'English label']) {
        final f = find.widgetWithText(TextField, label);
        await t.ensureVisible(f);
        await t.pumpAndSettle();
        _onScreen(f, label);
      }
    },
    'Legal pages': (t) async {
      await _tab(t, 'Legal pages');
      _onScreen(find.byKey(const Key('legal-status')), 'what is still blank');
      _onScreen(find.byKey(const Key('legal-save')), 'save');
      final last = find.byKey(const Key('legal-jurisdiction_city'));
      for (var i = 0; i < 40 && last.hitTestable().evaluate().isEmpty; i++) {
        // from the page margin: a drag that starts on the long multi-line field scrolls that field instead
        final r = t.getRect(find.byKey(const Key('legal-list')));
        await t.dragFrom(Offset(r.left + 4, r.center.dy), const Offset(0, -100));
        await t.pumpAndSettle();
      }
      _onScreen(find.byKey(const Key('legal-jurisdiction_city')), 'last field reachable');
      _onScreen(find.byKey(const Key('legal-save')), 'save still reachable');
    },
    'Plans': (t) async {
      await _tab(t, 'Plans');
      expect(find.textContaining('Standard (100 acres'), findsOneWidget);
    },
  };
  setUpAll(() => dotenv.loadFromString(envString: 'PRIVACY_URL=https://x/privacy.html'));
  for (final s in _sizes.entries) {
    for (final c in cases.entries) {
      for (final scale in [1.0, 1.5]) {
        testWidgets('admin ${c.key} · ${s.key} · text ×$scale', (t) async {
          await _pump(t, s.value, scale);
          await c.value(t);
        });
      }
    }
  }
}
