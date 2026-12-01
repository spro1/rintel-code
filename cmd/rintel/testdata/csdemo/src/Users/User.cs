namespace Acme.Users;

public class User
{
    public string Name { get; set; }
    public int Age { get; }

    public User(string name, int age)
    {
        Name = name;
        Age = age;
    }

    public static User Guest() => new User("guest", 0);
}
