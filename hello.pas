// hello.pas
// Program to greet a user and ask about their location and pets
program HelloWorld;
var
  name: string;
  location: string;
  pets: array of boolean; // Assuming yes/no answers for now
begin
  write('Enter your name: ');
  readln(name);
  writeln('Hello, ', name, '. Where do you live?');
  readln(location);
  if length(location) = 0 then
    writeln('Location cannot be empty.')
  else begin
    writeln('You live in ', location); 
    write('Do you have pets? (yes/no): ');
    readln(pets[1]); // For demonstration; replace with proper array handling as needed
    if pets[1] then
      writeln('Great! How many do you have?');
  end;
end.
