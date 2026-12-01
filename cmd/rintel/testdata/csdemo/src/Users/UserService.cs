namespace Acme.Users;

public class UserService
{
    private readonly IUserRepository repo;

    public UserService(IUserRepository repo)
    {
        this.repo = repo;
    }

    public User Create(string name)
    {
        var user = new User(name, 18);
        this.repo.Save(user);
        return user;
    }
}
