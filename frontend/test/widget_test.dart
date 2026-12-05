import 'package:app/features/auth/presentation/change_password_page.dart';
import 'package:app/features/auth/presentation/sign_in_page.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:form_builder_validators/form_builder_validators.dart';
import 'package:material_ui/material_ui.dart';

Widget wrap(Widget child, {Locale locale = const Locale('en')}) => ProviderScope(
      child: MaterialApp(
        locale: locale,
        localizationsDelegates: const [
          ...AppLocalizations.localizationsDelegates,
          FormBuilderLocalizations.delegate,
        ],
        supportedLocales: AppLocalizations.supportedLocales,
        home: child,
      ),
    );

void main() {
  testWidgets('sign-in requires username and password before calling the API', (tester) async {
    await tester.pumpWidget(wrap(const SignInPage()));
    expect(find.text('Username'), findsOneWidget);
    expect(find.text('6-digit code'), findsNothing, reason: 'TOTP only after the server asks for it');
    await tester.tap(find.text('Sign in'));
    await tester.pumpAndSettle();
    expect(find.byType(SnackBar), findsNothing); // validation stopped it: no network call
    expect(find.text('This field cannot be empty.'), findsNWidgets(2));
  });

  testWidgets('change password checks length and confirmation', (tester) async {
    await tester.pumpWidget(wrap(const ChangePasswordPage()));
    final fields = find.byType(TextField);
    await tester.enterText(fields.at(0), 'temporary1');
    await tester.enterText(fields.at(1), 'short');
    await tester.enterText(fields.at(2), 'different');
    await tester.tap(find.text('Save password'));
    await tester.pumpAndSettle();
    expect(find.text('Use at least 10 characters'), findsOneWidget);
    expect(find.text('The passwords do not match'), findsOneWidget);
  });

  testWidgets('Hindi strings load', (tester) async {
    await tester.pumpWidget(wrap(const SignInPage(), locale: const Locale('hi')));
    expect(find.text('यूज़रनेम'), findsOneWidget);
    expect(find.text('साइन इन करें'), findsOneWidget);
  });
}
