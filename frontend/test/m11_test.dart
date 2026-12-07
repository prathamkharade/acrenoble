// M11: the owner deletes the farm (typed code, then cancel), in English and Hindi.
import 'package:app/core/format/org_format.dart';
import 'package:app/core/network/api_client.dart';
import 'package:app/features/settings/farm_deletion.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:cupertino_ui/cupertino_ui.dart' show GlobalCupertinoLocalizations;
import 'package:dio/dio.dart';
import 'package:flutter_localizations/flutter_localizations.dart' show GlobalWidgetsLocalizations;
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Format extends OrgFormatController {
  @override
  Future<OrgFormat> build() async => OrgFormat.fromJson({'date_format': 'dd/MM/yyyy', 'locale': 'en_IN'});
}

/// Answers like the server: /v1/org with or without a pending deletion.
Dio _dio(List<RequestOptions> log) {
  String? purgeAt;
  final d = Dio(BaseOptions(baseUrl: 'http://test'));
  d.interceptors.add(
    InterceptorsWrapper(
      onRequest: (o, h) {
        log.add(o);
        if (o.path == '/v1/org/deletion' && o.method == 'POST') purgeAt = '2027-01-07T10:00:00Z';
        if (o.path == '/v1/org/deletion' && o.method == 'DELETE') purgeAt = null;
        h.resolve(
          Response(
            requestOptions: o,
            statusCode: o.method == 'GET' ? 200 : (o.method == 'POST' ? 202 : 204),
            data: o.method == 'GET' ? {'code': 'sahyadri', 'deletion_purge_at': purgeAt} : null,
          ),
        );
      },
    ),
  );
  return d;
}

Widget _app(Dio dio, {Locale locale = const Locale('en')}) => ProviderScope(
  overrides: [dioProvider.overrideWithValue(dio), orgFormatProvider.overrideWith(_Format.new)],
  child: MaterialApp(
    locale: locale,
    localizationsDelegates: const [
      // same as lib/app/app.dart, so Hindi has Material's strings too
      AppLocalizations.delegate,
      GlobalMaterialLocalizations.delegate,
      GlobalWidgetsLocalizations.delegate,
      GlobalCupertinoLocalizations.delegate,
    ],
    supportedLocales: AppLocalizations.supportedLocales,
    home: const Scaffold(body: FarmDeletionTile()),
  ),
);

void main() {
  testWidgets('owner deletes the farm only after typing its code, then cancels', (tester) async {
    final log = <RequestOptions>[];
    await tester.pumpWidget(_app(_dio(log)));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('farm-delete')));
    await tester.pumpAndSettle();
    final confirm = find.byKey(const Key('farm-delete-confirm'));
    expect(tester.widget<FilledButton>(confirm).onPressed, isNull);
    await tester.enterText(find.byKey(const Key('farm-delete-code')), 'other');
    await tester.pump();
    expect(tester.widget<FilledButton>(confirm).onPressed, isNull);
    await tester.enterText(find.byKey(const Key('farm-delete-code')), 'Sahyadri ');
    await tester.pump();
    await tester.tap(confirm);
    await tester.pumpAndSettle();
    final post = log.lastWhere((o) => o.method == 'POST');
    expect(post.data, {'confirm': 'Sahyadri'});
    expect(find.text('This farm will be deleted on 07/01/2027'), findsOneWidget);

    await tester.tap(find.byKey(const Key('farm-deletion-cancel')));
    await tester.pumpAndSettle();
    expect(log.last.method, 'GET');
    expect(log.where((o) => o.method == 'DELETE'), hasLength(1));
    expect(find.byKey(const Key('farm-delete')), findsOneWidget);
  });

  testWidgets('Hindi: farm deletion is translated', (tester) async {
    await tester.pumpWidget(_app(_dio([]), locale: const Locale('hi')));
    await tester.pumpAndSettle();
    expect(find.text('फ़ार्म हटाएँ'), findsOneWidget);
  });
}
