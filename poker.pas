// poker.pas
program Poker;

uses
  SysUtils, Math;

const
  SUITS: array[0..3] of Char = ('H', 'D', 'C', 'S');
  RANKS: array[0..12] of string = ('2', '3', '4', '5', '6', '7', '8', '9', '10', 'J', 'Q', 'K', 'A');

type
  Card = record
    suit: Char;
    rank: Integer;
  end;

  Hand = array[1..5] of Card;

var
  deck: array[1..52] of Card;
  playerHand, computerHand: Hand;
  playerScore, computerScore: Integer;
  choice: Char;
  discardCount: Integer;
  discardIndices: array[1..5] of Boolean;
  i, j, k: Integer;

{--------------------------------------------------------------------
 |  Procedure: InitializeDeck
 |  Purpose : Create a standard 52-card deck.
 --------------------------------------------------------------------}
procedure InitializeDeck;
var
  index: Integer;
  s, r: Integer;
begin
  index := 1;
  for s := 0 to 3 do
    for r := 0 to 12 do
    begin
      deck[index].suit := SUITS[s];
      deck[index].rank := r;
      Inc(index);
    end;
end;

{--------------------------------------------------------------------
 |  Procedure: ShuffleDeck
 |  Purpose : Shuffle the deck using the Fisher-Yates algorithm.
 --------------------------------------------------------------------}
procedure ShuffleDeck;
var
  i, j: Integer;
  temp: Card;
begin
  Randomize;
  for i := 52 downto 2 do
  begin
    j := Random(52) + 1;
    temp := deck[i];
    deck[i] := deck[j];
    deck[j] := temp;
  end;
end;

{--------------------------------------------------------------------
 |  Function: DealHand
 |  Purpose : Deal a hand of 5 cards from the deck.
 |  Returns  : The dealt hand.
 --------------------------------------------------------------------}
function DealHand: Hand;
var
  hand: Hand;
  i: Integer;
begin
  for i := 1 to 5 do
  begin
    hand[i] := deck[i];
  end;
  DealHand := hand;
end;

{--------------------------------------------------------------------
 |  Procedure: DisplayHand
 |  Purpose : Display a hand of cards.
 |  Param    : hand - The hand to display.
 |              player - True if it's the player's hand.
 --------------------------------------------------------------------}
procedure DisplayHand(hand: Hand; player: Boolean);
var
  i: Integer;
begin
  if player then
    WriteLn('Your hand: ')
  else
    WriteLn('Computer''s hand: ');
  
  for i := 1 to 5 do
  begin
    Write(RANKS[hand[i].rank], ' of ', hand[i].suit, ' ');
  end;
  WriteLn;
end;

{--------------------------------------------------------------------
 |  Function: EvaluateHand
 |  Purpose : Evaluate the strength of a hand and return a score.
 |  Returns  : The score representing the hand strength.
 --------------------------------------------------------------------}
function EvaluateHand(hand: Hand): Integer;
var
  ranks: array[0..12] of Integer;
  pairs, threeOfAKind, fourOfAKind, fullHouse, flush, straight, straightFlush: Boolean;
  i, j: Integer;
begin
  // Reset ranks
  for i := 0 to 12 do
    ranks[i] := 0;
  
  // Count ranks
  for i := 1 to 5 do
    Inc(ranks[hand[i].rank]);
  
  // Check for pairs, three-of-a-kind, four-of-a-kind
  pairs := False;
  threeOfAKind := False;
  fourOfAKind := False;
  for i := 0 to 12 do
  begin
    if ranks[i] = 2 then
      pairs := True
    else if ranks[i] = 3 then
      threeOfAKind := True
    else if ranks[i] = 4 then
      fourOfAKind := True;
  end;
  
  // Check for full house (pair + three-of-a-kind)
  fullHouse := pairs and threeOfAKind;
  
  // Check for flush (all cards of the same suit)
  flush := True;
  for i := 2 to 5 do
    if hand[i].suit <> hand[1].suit then
    begin
      flush := False;
      Break;
    end;
  
  // Check for straight (5 consecutive ranks)
  straight := True;
  for i := 1 to 4 do
    if hand[i+1].rank <> hand[i].rank + 1 then
    begin
      straight := False;
      Break;
    end;
  
  // Check for straight flush (straight + flush)
  straightFlush := straight and flush;
  
  // Calculate score based on hand strength
  if straightFlush then
    EvaluateHand := 9
  else if fourOfAKind then
    EvaluateHand := 8
  else if fullHouse then
    EvaluateHand := 7
  else if flush then
    EvaluateHand := 6
  else if straight then
    EvaluateHand := 5
  else if threeOfAKind then
    EvaluateHand := 4
  else if pairs then
    EvaluateHand := 3
  else
    EvaluateHand := 2; // High card
end;

{--------------------------------------------------------------------
 |  Procedure: DiscardCards
 |  Purpose : Allow the player to discard cards and replace them.
 --------------------------------------------------------------------}
procedure DiscardCards(var hand: Hand);
var
  i: Integer;
begin
  WriteLn('Enter the positions of the cards you want to discard (1-5), separated by spaces: ');
  ReadLn;
  
  // For simplicity, assume the player discards the first card
  // In a real implementation, parse the input to determine which cards to discard
  hand[1] := deck[6]; // Replace the first card with the next card in the deck
end;

{--------------------------------------------------------------------
 |  Procedure: PlayRound
 |  Purpose : Play a single round of poker.
 --------------------------------------------------------------------}
procedure PlayRound;
begin
  InitializeDeck;
  ShuffleDeck;
  
  playerHand := DealHand;
  computerHand := DealHand;
  
  WriteLn('Welcome to 5-Card Draw Poker!');
  DisplayHand(playerHand, True);
  
  // Player's turn to discard
  WriteLn('Do you want to discard any cards? (Y/N): ');
  ReadLn(choice);
  
  if UpCase(choice) = 'Y' then
  begin
    DiscardCards(playerHand);
    WriteLn('Your new hand: ');
    DisplayHand(playerHand, True);
  end;
  
  // Computer's turn to discard (simulated)
  computerHand[1] := deck[6]; // Replace the first card with the next card in the deck
  
  // Evaluate hands
  playerScore := EvaluateHand(playerHand);
  computerScore := EvaluateHand(computerHand);
  
  WriteLn('Computer''s hand: ');
  DisplayHand(computerHand, False);
  
  // Determine the winner
  if playerScore > computerScore then
    WriteLn('You win this round!')
  else if playerScore < computerScore then
    WriteLn('Computer wins this round!')
  else
    WriteLn('It''s a tie!');
end;

begin
  PlayRound;
end.