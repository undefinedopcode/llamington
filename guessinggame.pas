// guessinggame.pas
program GuessingGame;

{$APPTYPE CONSOLE}
uses
  SysUtils, Math;

var
  secretNumber: Integer;
  guess: Integer;
  attempts: Integer := 0;
  difficulty: Char;
  validGuess: Boolean;

{--------------------------------------------------------------------
 |  Function: GetValidInput
 |  Purpose : Prompt the user until a valid integer is entered.
 |  Returns  : The integer value entered by the user.
 --------------------------------------------------------------------}
function GetValidInput(prompt: string): Integer;
var
  input: string;
begin
  repeat
    WriteLn(prompt);
    ReadLn(input);
    validGuess := TryStrToIntDef(input, 0, guess);
    if not validGuess then
      WriteLn('Invalid input. Please enter a valid integer.');
  until validGuess;
  Result := guess;
end;

{--------------------------------------------------------------------
 |  Procedure: SetupGame
 |  Purpose : Determine difficulty, seed RNG, and display welcome text.
 --------------------------------------------------------------------}
procedure SetupGame;
begin
  // Prompt for difficulty
  WriteLn('Choose difficulty level (E for Easy, M for Medium, H for Hard):');
  ReadLn(difficulty);

  case LowerCase(difficulty) of
    'e': secretNumber := Random(10) + 1;
    'm': secretNumber := Random(100) + 1;
    'h': secretNumber := Random(10000) + 1;
  else
    WriteLn('Invalid difficulty level. Please choose E, M, or H.');
    // Default to Medium after an invalid entry
    secretNumber := Random(100) + 1;
  end;

  Randomize; // Ensure the RNG is properly seeded

  // Welcome message
  case LowerCase(difficulty) of
    'e': WriteLn('Welcome to Easy mode! Guess a number between 1 and 10.');
    'm': WriteLn('Welcome to Medium mode! Guess a number between 1 and 100.');
    'h': WriteLn('Welcome to Hard mode! Guess a number between 1 and 10000.');
  else
    WriteLn('Welcome to Medium mode! Guess a number between 1 and 100.');
  end;
end;

begin
  SetupGame;

  // Game loop
  repeat
    guess := GetValidInput('Enter your guess: ');
    Inc(attempts);

    if guess < secretNumber then
      WriteLn('Too low! Try again.')
    else if guess > secretNumber then
      WriteLn('Too high! Try again.')
    else
      WriteLn('Congratulations! You guessed the number in ', attempts,
        ' attempt(s).');
  until guess = secretNumber;
end.
