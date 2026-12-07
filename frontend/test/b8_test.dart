// M10c-B8 integrations & AI: Ask your farm (off → consent → on, chat sends history, AI label on answers, not
// set up on the server), vendor clouds (values text ⇄ map, create body, read-now results), device form pickers
// by transport (vendor cloud / downlink key).

import 'dart:io';

import 'package:app/core/access/org_access.dart';
import 'package:app/core/pagination/paged.dart';
import 'package:app/core/storage/local_cache.dart';
import 'package:app/features/assets/presentation/asset_specs.dart';
import 'package:app/features/assets/presentation/vendor_connections_page.dart';
import 'package:app/features/insights/presentation/ask_page.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:app/shared/data/entity_api.dart';
import 'package:app/shared/widgets/record_form.dart';
import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Api extends EntityApi {
  _Api(this.data) : super(Dio());
  final Map<String, Map<String, dynamic>> data;
  final calls = <(String, String, Map<String, dynamic>)>[];
  Map<String, dynamic> Function(String path, Map<String, dynamic> body)? onPost;

  @override
  Future<PageData<ApiRow>> list(String path, ListQuery q, String? cursor) async =>
      PageData.fromJson(data[path] ?? const {'items': []}, ApiRow.new);
  @override
  Future<Map<String, dynamic>> get(String path, [Map<String, dynamic>? q]) async => data[path] ?? const {'items': []};
  @override
  Future<Map<String, dynamic>> post(String path, Map<String, dynamic> body) async {
    calls.add(('POST', path, body));
    return onPost?.call(path, body) ?? const {};
  }

  @override
  Future<Map<String, dynamic>> put(String path, Map<String, dynamic> body) async {
    calls.add(('PUT', path, body));
    data['/v1/ask/settings'] = {...?data['/v1/ask/settings'], ...body};
    return data['/v1/ask/settings']!;
  }

  @override
  Future<Map<String, dynamic>> patch(String path, int version, Map<String, dynamic> body) async {
    calls.add(('PATCH', path, {...body, '_version': version}));
    return const {};
  }

  @override
  Future<FieldOptions> options(String path, String Function(Map<String, dynamic>) label, {String id = 'id'}) async =>
      const [('vc1', 'Starter cloud')];
}

class _Access extends OrgAccessController {
  _Access(this.admin);
  final bool admin;
  @override
  Future<OrgAccess> build() async =>
      admin ? const OrgAccess(isOwner: true) : const OrgAccess(codes: {'reports.view'}, seeMoney: false);
}

Widget _app(_Api api, Widget home, {bool admin = true}) => ProviderScope(
  overrides: [entityApiProvider.overrideWithValue(api), orgAccessProvider.overrideWith(() => _Access(admin))],
  child: MaterialApp(
    localizationsDelegates: AppLocalizations.localizationsDelegates,
    supportedLocales: AppLocalizations.supportedLocales,
    home: home,
  ),
);

void main() {
  setUpAll(() async => LocalCache.initAt(Directory.systemTemp.createTempSync('b8').path));

  testWidgets('ask: off → admin reads the notice and turns it on', (t) async {
    final api = _Api({
      '/v1/ask/settings': {'available': true, 'enabled': false, 'used_today': 0, 'daily_limit': 50},
    });
    await t.pumpWidget(_app(api, const AskPage()));
    await t.pumpAndSettle();
    expect(find.textContaining('Anthropic'), findsOneWidget, reason: 'the notice says where questions go');
    await t.tap(find.byKey(const Key('ask-turn-on')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('ask-consent-ok')));
    await t.pumpAndSettle();
    expect(api.calls.single.$2, '/v1/ask/settings');
    expect(api.calls.single.$3, {'enabled': true});
    expect(find.byKey(const Key('ask-input')), findsOneWidget);
  });

  testWidgets('ask: a member without settings.edit sees who can turn it on', (t) async {
    final api = _Api({
      '/v1/ask/settings': {'available': true, 'enabled': false},
    });
    await t.pumpWidget(_app(api, const AskPage(), admin: false));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('ask-turn-on')), findsNothing);
    expect(find.text('An admin can turn it on.'), findsOneWidget);
  });

  testWidgets('ask: not set up on the server', (t) async {
    final api = _Api({
      '/v1/ask/settings': {'available': false, 'enabled': true},
    });
    await t.pumpWidget(_app(api, const AskPage()));
    await t.pumpAndSettle();
    expect(find.text('Ask your farm is not set up on this server.'), findsOneWidget);
    expect(find.byKey(const Key('ask-input')), findsNothing);
  });

  testWidgets('ask: answers are labelled AI and the next question carries the history', (t) async {
    final api = _Api({
      '/v1/ask/settings': {'available': true, 'enabled': true, 'used_today': 1, 'daily_limit': 50},
    });
    var n = 0;
    api.onPost = (path, body) => {
      'answer': 'Urea is low: 20 kg left (${++n})',
      'tools': ['stock_items', 'stock_items'],
      'ai': true,
    };
    await t.pumpWidget(_app(api, const AskPage()));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('ask-input')), 'What is low on stock?');
    await t.tap(find.byKey(const Key('ask-send')));
    await t.pumpAndSettle();
    expect(api.calls.last.$3, {'question': 'What is low on stock?', 'history': <Map<String, dynamic>>[]});
    expect(find.text('Urea is low: 20 kg left (1)'), findsOneWidget);
    expect(find.textContaining('AI answer'), findsOneWidget);
    expect(find.text('Looked at: stock_items'), findsOneWidget);
    await t.enterText(find.byKey(const Key('ask-input')), 'And seeds?');
    await t.tap(find.byKey(const Key('ask-send')));
    await t.pumpAndSettle();
    expect(api.calls.last.$3['history'], [
      {'q': 'What is low on stock?', 'a': 'Urea is low: 20 kg left (1)'},
    ]);
    expect(find.byKey(const Key('ask-answer')), findsNWidgets(2));
  });

  test('vendor values text ⇄ map', () {
    expect(textToPaths('power = data.pump.kw\n state=data.on \n\nbad line'), {
      'power': 'data.pump.kw',
      'state': 'data.on',
    });
    expect(pathsToText({'state': 'data.on', 'power': 'data.pump.kw'}), 'power = data.pump.kw\nstate = data.on');
  });

  testWidgets('vendor clouds: create sends value_paths as a map; read now lists each device', (t) async {
    final api = _Api({
      '/v1/vendor-connections': {
        'items': [
          {
            'id': 'vc1',
            'name': 'Starter cloud',
            'devices': 2,
            'active': true,
            'last_status': 'ok',
            'version': 3,
            'value_paths': {'power': 'data.kw'},
          },
        ],
      },
    });
    api.onPost = (path, body) => path.endsWith('/poll')
        ? {
            'items': [
              {
                'name': 'Starter',
                'ok': true,
                'values': {'power': 3.5},
              },
              {'name': 'Inverter', 'ok': false, 'error': 'vendor answered 401'},
            ],
          }
        : const {};
    await t.binding.setSurfaceSize(const Size(800, 1400));
    addTearDown(() => t.binding.setSurfaceSize(null));
    await t.pumpWidget(_app(api, const VendorConnectionsPage()));
    await t.pumpAndSettle();
    expect(find.text('2 devices'), findsOneWidget);

    await t.tap(find.byKey(const Key('vendor-poll-Starter cloud')));
    await t.pumpAndSettle();
    expect(find.text('1 of 2 devices answered'), findsOneWidget);
    expect(find.text('vendor answered 401'), findsOneWidget);
    await t.tap(find.text('Close'));
    await t.pumpAndSettle();

    await t.tap(find.byKey(const Key('vendor-add')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('vendor-name')), 'Inverter cloud');
    await t.enterText(find.byKey(const Key('vendor-base_url')), 'https://api.example.com/v1');
    await t.enterText(find.byKey(const Key('vendor-read_path')), '/plants/{ext_id}');
    await t.enterText(find.byKey(const Key('vendor-value_paths_text')), 'generation = data.e_total\npower = data.p');
    await t.tap(find.byKey(const Key('vendor-save')));
    await t.pumpAndSettle();
    final c = api.calls.last;
    expect(c.$2, '/v1/vendor-connections');
    expect(c.$3['value_paths'], {'generation': 'data.e_total', 'power': 'data.p'});
    expect(c.$3.containsKey('value_paths_text'), isFalse);
    expect(c.$3.containsKey('token'), isFalse, reason: 'empty token = keep / none');
  });

  testWidgets('device form: vendor cloud picker for vendor-api, downlink key for LoRaWAN', (t) async {
    late List<FieldSpec> vendor, lora, http;
    await t.pumpWidget(
      _app(
        _Api({}),
        Consumer(
          builder: (context, ref, _) {
            final sp = AssetSpecs(ref, AppLocalizations.of(context), 'en');
            vendor = sp.device('vendor-api');
            lora = sp.device('lorawan');
            http = sp.device('http');
            return const SizedBox();
          },
        ),
      ),
    );
    await t.pumpAndSettle();
    List<String> keys(List<FieldSpec> f) => f.map((x) => x.key).toList();
    expect(keys(vendor), contains('connection_id'));
    expect(keys(vendor), isNot(contains('downlink_key_id')));
    expect(keys(lora), contains('downlink_key_id'));
    expect(keys(http), isNot(anyOf(contains('connection_id'), contains('downlink_key_id'))));
  });
}
